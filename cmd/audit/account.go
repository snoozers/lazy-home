package main

import (
	"context"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudtrail"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	iamtypes "github.com/aws/aws-sdk-go-v2/service/iam/types"
)

// AccountSummaryAPI は *iam.Client が満たす、アカウントの集計を読むインターフェース。
type AccountSummaryAPI interface {
	GetAccountSummary(ctx context.Context, params *iam.GetAccountSummaryInput, optFns ...func(*iam.Options)) (*iam.GetAccountSummaryOutput, error)
}

// AccessKeysAPI は *iam.Client が満たす、IAM ユーザーとアクセスキーを列挙するインターフェース。
type AccessKeysAPI interface {
	iam.ListUsersAPIClient
	iam.ListAccessKeysAPIClient
}

// TrailAPI は *cloudtrail.Client が満たす、証跡の設定と状態を読むインターフェース。
type TrailAPI interface {
	DescribeTrails(ctx context.Context, params *cloudtrail.DescribeTrailsInput, optFns ...func(*cloudtrail.Options)) (*cloudtrail.DescribeTrailsOutput, error)
	GetTrailStatus(ctx context.Context, params *cloudtrail.GetTrailStatusInput, optFns ...func(*cloudtrail.Options)) (*cloudtrail.GetTrailStatusOutput, error)
}

// checkRootAccount はルートユーザーに MFA があり、アクセスキーがないことを確かめる。
func checkRootAccount(api AccountSummaryAPI) Check {
	const name = "ルートユーザー"
	return Check{Name: name, Run: func(ctx context.Context) ([]Finding, error) {
		out, err := api.GetAccountSummary(ctx, &iam.GetAccountSummaryInput{})
		if err != nil {
			return nil, fmt.Errorf("アカウントの集計を読めません: %w", err)
		}

		var found []Finding
		if out.SummaryMap[string(iamtypes.SummaryKeyTypeAccountMFAEnabled)] != 1 {
			found = append(found, Finding{Check: name, Detail: "ルートユーザーに MFA が設定されていません"})
		}
		if out.SummaryMap[string(iamtypes.SummaryKeyTypeAccountAccessKeysPresent)] != 0 {
			found = append(found, Finding{Check: name, Detail: "ルートユーザーにアクセスキーがあります"})
		}
		return found, nil
	}}
}

// checkAccessKeys は IAM ユーザーに長期のアクセスキーがないことを確かめる。
// このプロジェクトはアクセスキーを使わない（GitHub Actions は OIDC、人は aws login）ので、無効のキーも問題として出す。
func checkAccessKeys(api AccessKeysAPI) Check {
	const name = "IAM ユーザーのアクセスキー"
	return Check{Name: name, Run: func(ctx context.Context) ([]Finding, error) {
		var found []Finding
		users := iam.NewListUsersPaginator(api, &iam.ListUsersInput{})
		for users.HasMorePages() {
			page, err := users.NextPage(ctx)
			if err != nil {
				return found, fmt.Errorf("IAM ユーザーを列挙できません: %w", err)
			}
			for _, u := range page.Users {
				keys, err := userAccessKeys(ctx, api, aws.ToString(u.UserName))
				if err != nil {
					return found, err
				}
				for _, k := range keys {
					found = append(found, Finding{Check: name, Detail: fmt.Sprintf(
						"ユーザー %s にアクセスキー %s（%s）があります", aws.ToString(u.UserName), aws.ToString(k.AccessKeyId), k.Status)})
				}
			}
		}
		return found, nil
	}}
}

func userAccessKeys(ctx context.Context, api iam.ListAccessKeysAPIClient, user string) ([]iamtypes.AccessKeyMetadata, error) {
	var keys []iamtypes.AccessKeyMetadata
	p := iam.NewListAccessKeysPaginator(api, &iam.ListAccessKeysInput{UserName: aws.String(user)})
	for p.HasMorePages() {
		page, err := p.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("ユーザー %s のアクセスキーを列挙できません: %w", user, err)
		}
		keys = append(keys, page.AccessKeyMetadata...)
	}
	return keys, nil
}

// checkCloudTrail は、全リージョンの操作を記録する証跡が 1 つ以上あり、記録中であることを確かめる。
func checkCloudTrail(api TrailAPI) Check {
	const name = "CloudTrail"
	return Check{Name: name, Run: func(ctx context.Context) ([]Finding, error) {
		out, err := api.DescribeTrails(ctx, &cloudtrail.DescribeTrailsInput{IncludeShadowTrails: aws.Bool(true)})
		if err != nil {
			return nil, fmt.Errorf("証跡を列挙できません: %w", err)
		}

		for _, t := range out.TrailList {
			if !aws.ToBool(t.IsMultiRegionTrail) {
				continue
			}
			status, err := api.GetTrailStatus(ctx, &cloudtrail.GetTrailStatusInput{Name: t.TrailARN})
			if err != nil {
				return nil, fmt.Errorf("証跡 %s の状態を読めません: %w", aws.ToString(t.TrailARN), err)
			}
			if aws.ToBool(status.IsLogging) {
				return nil, nil
			}
		}
		return []Finding{{Check: name, Detail: "全リージョンを対象にした記録中の証跡がありません"}}, nil
	}}
}
