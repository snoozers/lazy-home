package main

import (
	"context"
	"fmt"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudformation"
	cfntypes "github.com/aws/aws-sdk-go-v2/service/cloudformation/types"
)

// DriftAPI は *cloudformation.Client が満たす、スタックのドリフトを検出・参照するインターフェース。
type DriftAPI interface {
	DetectStackDrift(ctx context.Context, params *cloudformation.DetectStackDriftInput, optFns ...func(*cloudformation.Options)) (*cloudformation.DetectStackDriftOutput, error)
	DescribeStackDriftDetectionStatus(ctx context.Context, params *cloudformation.DescribeStackDriftDetectionStatusInput, optFns ...func(*cloudformation.Options)) (*cloudformation.DescribeStackDriftDetectionStatusOutput, error)
	cloudformation.DescribeStackResourceDriftsAPIClient
}

// checkDrift は、スタックのリソースがテンプレートから手作業で変えられていないか（ドリフト）を確かめる。
// 検出は非同期なので、interval ごとに最大 maxPolls 回まで状態を確かめる。
func checkDrift(api DriftAPI, stacks []string, interval time.Duration, maxPolls int) Check {
	const name = "スタックのドリフト"
	return Check{Name: name, Run: func(ctx context.Context) ([]Finding, error) {
		var found []Finding
		for _, stack := range stacks {
			status, err := detectDrift(ctx, api, stack, interval, maxPolls)
			if err != nil {
				return found, err
			}

			switch {
			case status == nil:
				found = append(found, Finding{Check: name, Detail: fmt.Sprintf("%s のドリフト検出が時間内に終わりませんでした", stack)})
			case status.DetectionStatus == cfntypes.StackDriftDetectionStatusDetectionFailed:
				found = append(found, Finding{Check: name, Detail: fmt.Sprintf(
					"%s のドリフト検出が失敗しました: %s", stack, aws.ToString(status.DetectionStatusReason))})
			case status.StackDriftStatus == cfntypes.StackDriftStatusDrifted:
				drifted, err := driftedResources(ctx, api, stack)
				if err != nil {
					return found, err
				}
				for _, d := range drifted {
					found = append(found, Finding{Check: name, Detail: fmt.Sprintf("%s の %s（%s）が %s",
						stack, aws.ToString(d.LogicalResourceId), aws.ToString(d.ResourceType), d.StackResourceDriftStatus)})
				}
			}
		}
		return found, nil
	}}
}

// detectDrift はドリフト検出を始め、終わるまで待つ。maxPolls 回待っても終わらなければ nil を返す。
func detectDrift(ctx context.Context, api DriftAPI, stack string, interval time.Duration, maxPolls int) (*cloudformation.DescribeStackDriftDetectionStatusOutput, error) {
	started, err := api.DetectStackDrift(ctx, &cloudformation.DetectStackDriftInput{StackName: aws.String(stack)})
	if err != nil {
		return nil, fmt.Errorf("%s のドリフト検出を始められません: %w", stack, err)
	}

	for range maxPolls {
		if err := sleep(ctx, interval); err != nil {
			return nil, err
		}
		status, err := api.DescribeStackDriftDetectionStatus(ctx, &cloudformation.DescribeStackDriftDetectionStatusInput{
			StackDriftDetectionId: started.StackDriftDetectionId,
		})
		if err != nil {
			return nil, fmt.Errorf("%s のドリフト検出の状態を読めません: %w", stack, err)
		}
		if status.DetectionStatus != cfntypes.StackDriftDetectionStatusDetectionInProgress {
			return status, nil
		}
	}
	return nil, nil
}

func driftedResources(ctx context.Context, api cloudformation.DescribeStackResourceDriftsAPIClient, stack string) ([]cfntypes.StackResourceDrift, error) {
	var drifts []cfntypes.StackResourceDrift
	p := cloudformation.NewDescribeStackResourceDriftsPaginator(api, &cloudformation.DescribeStackResourceDriftsInput{
		StackName: aws.String(stack),
		StackResourceDriftStatusFilters: []cfntypes.StackResourceDriftStatus{
			cfntypes.StackResourceDriftStatusModified,
			cfntypes.StackResourceDriftStatusDeleted,
		},
	})
	for p.HasMorePages() {
		page, err := p.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("%s のドリフトしたリソースを読めません: %w", stack, err)
		}
		drifts = append(drifts, page.StackResourceDrifts...)
	}
	return drifts, nil
}

// sleep は d だけ待つ。その間に ctx が終わったらすぐ ctx のエラーを返す。
func sleep(ctx context.Context, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if d <= 0 {
		return nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
