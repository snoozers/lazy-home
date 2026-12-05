package main

import (
	"context"
	"errors"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudformation"
	cfntypes "github.com/aws/aws-sdk-go-v2/service/cloudformation/types"
)

// fakeDrift は driftAPI の fake 実装。statuses はスタック名ごとに、DescribeStackDriftDetectionStatus が順に返す値。
type fakeDrift struct {
	statuses  map[string][]cloudformation.DescribeStackDriftDetectionStatusOutput
	drifts    map[string][]cfntypes.StackResourceDrift
	detectErr error
	polls     map[string]int
}

func (f *fakeDrift) DetectStackDrift(_ context.Context, in *cloudformation.DetectStackDriftInput, _ ...func(*cloudformation.Options)) (*cloudformation.DetectStackDriftOutput, error) {
	if f.detectErr != nil {
		return nil, f.detectErr
	}
	// 検出 ID にスタック名をそのまま使う。
	return &cloudformation.DetectStackDriftOutput{StackDriftDetectionId: in.StackName}, nil
}

func (f *fakeDrift) DescribeStackDriftDetectionStatus(_ context.Context, in *cloudformation.DescribeStackDriftDetectionStatusInput, _ ...func(*cloudformation.Options)) (*cloudformation.DescribeStackDriftDetectionStatusOutput, error) {
	stack := aws.ToString(in.StackDriftDetectionId)
	seq := f.statuses[stack]
	i := min(f.polls[stack], len(seq)-1)
	f.polls[stack]++
	out := seq[i]
	return &out, nil
}

func (f *fakeDrift) DescribeStackResourceDrifts(_ context.Context, in *cloudformation.DescribeStackResourceDriftsInput, _ ...func(*cloudformation.Options)) (*cloudformation.DescribeStackResourceDriftsOutput, error) {
	return &cloudformation.DescribeStackResourceDriftsOutput{StackResourceDrifts: f.drifts[aws.ToString(in.StackName)]}, nil
}

func detection(status cfntypes.StackDriftDetectionStatus, drift cfntypes.StackDriftStatus) cloudformation.DescribeStackDriftDetectionStatusOutput {
	return cloudformation.DescribeStackDriftDetectionStatusOutput{DetectionStatus: status, StackDriftStatus: drift}
}

var (
	inProgress = detection(cfntypes.StackDriftDetectionStatusDetectionInProgress, "")
	inSync     = detection(cfntypes.StackDriftDetectionStatusDetectionComplete, cfntypes.StackDriftStatusInSync)
	drifted    = detection(cfntypes.StackDriftDetectionStatusDetectionComplete, cfntypes.StackDriftStatusDrifted)
	failed     = detection(cfntypes.StackDriftDetectionStatusDetectionFailed, "")
)

func TestCheckDrift(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		statuses map[string][]cloudformation.DescribeStackDriftDetectionStatusOutput
		drifts   map[string][]cfntypes.StackResourceDrift
		want     []string
	}{
		{
			name:     "all stacks in sync after polling",
			statuses: map[string][]cloudformation.DescribeStackDriftDetectionStatusOutput{"app": {inProgress, inSync}, "boot": {inSync}},
		},
		{
			name:     "drifted resources are listed",
			statuses: map[string][]cloudformation.DescribeStackDriftDetectionStatusOutput{"app": {drifted}, "boot": {inSync}},
			drifts: map[string][]cfntypes.StackResourceDrift{"app": {{
				LogicalResourceId:        aws.String("WakeFunctionRole"),
				ResourceType:             aws.String("AWS::IAM::Role"),
				StackResourceDriftStatus: cfntypes.StackResourceDriftStatusModified,
			}}},
			want: []string{"app の WakeFunctionRole"},
		},
		{
			name:     "detection failure is reported per stack",
			statuses: map[string][]cloudformation.DescribeStackDriftDetectionStatusOutput{"app": {failed}, "boot": {inSync}},
			want:     []string{"app"},
		},
		{
			name:     "detection that never finishes is reported",
			statuses: map[string][]cloudformation.DescribeStackDriftDetectionStatusOutput{"app": {inProgress}, "boot": {inSync}},
			want:     []string{"終わりませんでした"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			fake := &fakeDrift{statuses: tt.statuses, drifts: tt.drifts, polls: map[string]int{}}

			got, err := checkDrift(fake, []string{"app", "boot"}, 0, 3).Run(context.Background())

			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			assertDetailsContain(t, got, tt.want...)
		})
	}
}

func TestCheckDrift_DetectError(t *testing.T) {
	t.Parallel()

	fake := &fakeDrift{detectErr: errors.New("AccessDenied"), polls: map[string]int{}}

	got, err := checkDrift(fake, []string{"app"}, 0, 3).Run(context.Background())

	if err == nil {
		t.Fatalf("want error, got findings %+v", got)
	}
}

func TestCheckDrift_StopsWhenContextIsCanceled(t *testing.T) {
	t.Parallel()

	fake := &fakeDrift{
		statuses: map[string][]cloudformation.DescribeStackDriftDetectionStatusOutput{"app": {inProgress}},
		polls:    map[string]int{},
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := checkDrift(fake, []string{"app"}, 1, 3).Run(ctx)

	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}
