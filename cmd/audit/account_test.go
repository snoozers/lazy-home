package main

import (
	"context"
	"errors"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudtrail"
	cttypes "github.com/aws/aws-sdk-go-v2/service/cloudtrail/types"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	iamtypes "github.com/aws/aws-sdk-go-v2/service/iam/types"
)

type fakeIAM struct {
	summary   map[string]int32
	summErr   error
	users     []string
	keys      map[string][]iamtypes.AccessKeyMetadata
	listErr   error
	keysCalls []string
}

func (f *fakeIAM) GetAccountSummary(context.Context, *iam.GetAccountSummaryInput, ...func(*iam.Options)) (*iam.GetAccountSummaryOutput, error) {
	return &iam.GetAccountSummaryOutput{SummaryMap: f.summary}, f.summErr
}

func (f *fakeIAM) ListUsers(context.Context, *iam.ListUsersInput, ...func(*iam.Options)) (*iam.ListUsersOutput, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	users := make([]iamtypes.User, 0, len(f.users))
	for _, u := range f.users {
		users = append(users, iamtypes.User{UserName: aws.String(u)})
	}
	return &iam.ListUsersOutput{Users: users}, nil
}

func (f *fakeIAM) ListAccessKeys(_ context.Context, in *iam.ListAccessKeysInput, _ ...func(*iam.Options)) (*iam.ListAccessKeysOutput, error) {
	f.keysCalls = append(f.keysCalls, aws.ToString(in.UserName))
	return &iam.ListAccessKeysOutput{AccessKeyMetadata: f.keys[aws.ToString(in.UserName)]}, nil
}

func TestCheckRootAccount(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		summary map[string]int32
		err     error
		want    []string
		wantErr bool
	}{
		{name: "MFA on and no root keys", summary: map[string]int32{"AccountMFAEnabled": 1, "AccountAccessKeysPresent": 0}},
		{name: "MFA off", summary: map[string]int32{"AccountMFAEnabled": 0, "AccountAccessKeysPresent": 0}, want: []string{"MFA"}},
		{name: "root keys present", summary: map[string]int32{"AccountMFAEnabled": 1, "AccountAccessKeysPresent": 1}, want: []string{"アクセスキー"}},
		{name: "missing keys in summary are treated as bad", summary: map[string]int32{}, want: []string{"MFA"}},
		{name: "API error", err: errors.New("boom"), wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			check := checkRootAccount(&fakeIAM{summary: tt.summary, summErr: tt.err})
			got, err := check.Run(context.Background())

			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			assertDetailsContain(t, got, tt.want...)
		})
	}
}

func TestCheckAccessKeys(t *testing.T) {
	t.Parallel()

	t.Run("reports every key of every user", func(t *testing.T) {
		t.Parallel()

		fake := &fakeIAM{
			users: []string{"lazy-home", "old-deployer"},
			keys: map[string][]iamtypes.AccessKeyMetadata{
				"old-deployer": {{AccessKeyId: aws.String("AKIAEXAMPLE"), Status: iamtypes.StatusTypeInactive}},
			},
		}

		got, err := checkAccessKeys(fake).Run(context.Background())

		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		assertDetailsContain(t, got, "old-deployer")
		if len(fake.keysCalls) != 2 {
			t.Errorf("ListAccessKeys called for %v, want both users", fake.keysCalls)
		}
	})

	t.Run("no users", func(t *testing.T) {
		t.Parallel()

		got, err := checkAccessKeys(&fakeIAM{}).Run(context.Background())

		if err != nil || len(got) != 0 {
			t.Fatalf("got %+v, %v; want no findings", got, err)
		}
	})

	t.Run("API error", func(t *testing.T) {
		t.Parallel()

		_, err := checkAccessKeys(&fakeIAM{listErr: errors.New("boom")}).Run(context.Background())

		if err == nil {
			t.Fatal("want error")
		}
	})
}

type fakeCloudTrail struct {
	trails    []cttypes.Trail
	logging   map[string]bool
	descErr   error
	statusErr error
}

func (f *fakeCloudTrail) DescribeTrails(context.Context, *cloudtrail.DescribeTrailsInput, ...func(*cloudtrail.Options)) (*cloudtrail.DescribeTrailsOutput, error) {
	return &cloudtrail.DescribeTrailsOutput{TrailList: f.trails}, f.descErr
}

func (f *fakeCloudTrail) GetTrailStatus(_ context.Context, in *cloudtrail.GetTrailStatusInput, _ ...func(*cloudtrail.Options)) (*cloudtrail.GetTrailStatusOutput, error) {
	if f.statusErr != nil {
		return nil, f.statusErr
	}
	return &cloudtrail.GetTrailStatusOutput{IsLogging: aws.Bool(f.logging[aws.ToString(in.Name)])}, nil
}

func trail(arn string, multiRegion bool) cttypes.Trail {
	return cttypes.Trail{TrailARN: aws.String(arn), IsMultiRegionTrail: aws.Bool(multiRegion)}
}

func TestCheckCloudTrail(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		fake    *fakeCloudTrail
		want    []string
		wantErr bool
	}{
		{
			name: "multi-region trail is logging",
			fake: &fakeCloudTrail{trails: []cttypes.Trail{trail("t1", true)}, logging: map[string]bool{"t1": true}},
		},
		{
			name: "no trail",
			fake: &fakeCloudTrail{},
			want: []string{"記録中"},
		},
		{
			name: "trail exists but stopped",
			fake: &fakeCloudTrail{trails: []cttypes.Trail{trail("t1", true)}, logging: map[string]bool{"t1": false}},
			want: []string{"記録中"},
		},
		{
			name: "only single-region trail is not enough",
			fake: &fakeCloudTrail{trails: []cttypes.Trail{trail("t1", false)}, logging: map[string]bool{"t1": true}},
			want: []string{"記録中"},
		},
		{
			name:    "describe error",
			fake:    &fakeCloudTrail{descErr: errors.New("boom")},
			wantErr: true,
		},
		{
			name:    "status error",
			fake:    &fakeCloudTrail{trails: []cttypes.Trail{trail("t1", true)}, statusErr: errors.New("boom")},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, err := checkCloudTrail(tt.fake).Run(context.Background())

			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			assertDetailsContain(t, got, tt.want...)
		})
	}
}
