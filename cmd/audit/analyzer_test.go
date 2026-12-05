package main

import (
	"context"
	"errors"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/accessanalyzer"
	aatypes "github.com/aws/aws-sdk-go-v2/service/accessanalyzer/types"
)

type fakeAnalyzer struct {
	analyzers   []aatypes.AnalyzerSummary
	findings    []aatypes.FindingSummaryV2
	listErr     error
	findingsErr error
	gotFilter   map[string]aatypes.Criterion
}

func (f *fakeAnalyzer) ListAnalyzers(context.Context, *accessanalyzer.ListAnalyzersInput, ...func(*accessanalyzer.Options)) (*accessanalyzer.ListAnalyzersOutput, error) {
	return &accessanalyzer.ListAnalyzersOutput{Analyzers: f.analyzers}, f.listErr
}

func (f *fakeAnalyzer) ListFindingsV2(_ context.Context, in *accessanalyzer.ListFindingsV2Input, _ ...func(*accessanalyzer.Options)) (*accessanalyzer.ListFindingsV2Output, error) {
	f.gotFilter = in.Filter
	return &accessanalyzer.ListFindingsV2Output{Findings: f.findings}, f.findingsErr
}

func analyzer(arn string, status aatypes.AnalyzerStatus) aatypes.AnalyzerSummary {
	return aatypes.AnalyzerSummary{Arn: aws.String(arn), Status: status}
}

func TestCheckAccessAnalyzer(t *testing.T) {
	t.Parallel()

	active := []aatypes.AnalyzerSummary{analyzer("a1", aatypes.AnalyzerStatusActive)}

	tests := []struct {
		name    string
		fake    *fakeAnalyzer
		want    []string
		wantErr bool
	}{
		{
			name: "active analyzer without findings",
			fake: &fakeAnalyzer{analyzers: active},
		},
		{
			name: "no analyzer",
			fake: &fakeAnalyzer{},
			want: []string{"有効なアナライザー"},
		},
		{
			name: "analyzer not active",
			fake: &fakeAnalyzer{analyzers: []aatypes.AnalyzerSummary{analyzer("a1", aatypes.AnalyzerStatusDisabled)}},
			want: []string{"有効なアナライザー"},
		},
		{
			name: "active findings are reported",
			fake: &fakeAnalyzer{analyzers: active, findings: []aatypes.FindingSummaryV2{
				{Resource: aws.String("arn:aws:s3:::bucket"), ResourceType: aatypes.ResourceTypeAwsS3Bucket},
			}},
			want: []string{"arn:aws:s3:::bucket"},
		},
		{
			name:    "list analyzers error",
			fake:    &fakeAnalyzer{listErr: errors.New("boom")},
			wantErr: true,
		},
		{
			name:    "list findings error",
			fake:    &fakeAnalyzer{analyzers: active, findingsErr: errors.New("boom")},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, err := checkAccessAnalyzer(tt.fake).Run(context.Background())

			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			assertDetailsContain(t, got, tt.want...)
		})
	}
}

func TestCheckAccessAnalyzer_AsksOnlyForActiveFindings(t *testing.T) {
	t.Parallel()

	fake := &fakeAnalyzer{analyzers: []aatypes.AnalyzerSummary{analyzer("a1", aatypes.AnalyzerStatusActive)}}

	if _, err := checkAccessAnalyzer(fake).Run(context.Background()); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	status, ok := fake.gotFilter["status"]
	if !ok || len(status.Eq) != 1 || status.Eq[0] != string(aatypes.FindingStatusActive) {
		t.Errorf("filter = %+v, want status = ACTIVE", fake.gotFilter)
	}
}
