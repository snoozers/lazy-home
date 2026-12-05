package main

import (
	"context"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/accessanalyzer"
	aatypes "github.com/aws/aws-sdk-go-v2/service/accessanalyzer/types"
)

// AnalyzerAPI は *accessanalyzer.Client が満たす、アナライザーと検出結果を列挙するインターフェース。
type AnalyzerAPI interface {
	accessanalyzer.ListAnalyzersAPIClient
	accessanalyzer.ListFindingsV2APIClient
}

// checkAccessAnalyzer は、アカウント単位の IAM Access Analyzer（外部アクセス）が有効で、
// 未対応（ACTIVE）の検出結果がないことを確かめる。
// GitHub Actions の OIDC で引き受けるロールなど、意図した外部アクセスは infra/iam-roles.yaml のアーカイブルールで除いている。
func checkAccessAnalyzer(api AnalyzerAPI) Check {
	const name = "IAM Access Analyzer"
	return Check{Name: name, Run: func(ctx context.Context) ([]Finding, error) {
		arn, err := activeAccountAnalyzer(ctx, api)
		if err != nil {
			return nil, err
		}
		if arn == "" {
			return []Finding{{Check: name, Detail: "アカウント単位の有効なアナライザーがありません"}}, nil
		}

		var found []Finding
		p := accessanalyzer.NewListFindingsV2Paginator(api, &accessanalyzer.ListFindingsV2Input{
			AnalyzerArn: aws.String(arn),
			Filter: map[string]aatypes.Criterion{
				"status": {Eq: []string{string(aatypes.FindingStatusActive)}},
			},
		})
		for p.HasMorePages() {
			page, err := p.NextPage(ctx)
			if err != nil {
				return found, fmt.Errorf("検出結果を列挙できません: %w", err)
			}
			for _, f := range page.Findings {
				found = append(found, Finding{Check: name, Detail: fmt.Sprintf(
					"外部からアクセスできるリソースがあります: %s（%s）", aws.ToString(f.Resource), f.ResourceType)})
			}
		}
		return found, nil
	}}
}

func activeAccountAnalyzer(ctx context.Context, api accessanalyzer.ListAnalyzersAPIClient) (string, error) {
	p := accessanalyzer.NewListAnalyzersPaginator(api, &accessanalyzer.ListAnalyzersInput{Type: aatypes.TypeAccount})
	for p.HasMorePages() {
		page, err := p.NextPage(ctx)
		if err != nil {
			return "", fmt.Errorf("アナライザーを列挙できません: %w", err)
		}
		for _, a := range page.Analyzers {
			if a.Status == aatypes.AnalyzerStatusActive {
				return aws.ToString(a.Arn), nil
			}
		}
	}
	return "", nil
}
