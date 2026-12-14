package main

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/apigateway"
	"github.com/aws/aws-sdk-go-v2/service/apigatewayv2"
	agv2types "github.com/aws/aws-sdk-go-v2/service/apigatewayv2/types"
	"github.com/aws/aws-sdk-go-v2/service/cloudformation"
	"github.com/aws/aws-sdk-go-v2/service/lambda"
	lambdatypes "github.com/aws/aws-sdk-go-v2/service/lambda/types"
)

// endpointSpec は起床 API のあるべき設定。template.yaml と合わせる。
type endpointSpec struct {
	AppStack      string   // アプリのスタック名
	APILogicalID  string   // template.yaml の HTTP API の論理 ID
	Routes        []string // あってよいルート（これだけ）
	RateLimit     float64  // 毎秒の呼び出し上限
	BurstLimit    int32    // バースト上限
	FunctionNames []string // HTTP API から呼ばれる Lambda 関数名（リソースポリシーを確かめる）
}

// StackResourceAPI は *cloudformation.Client が満たす、スタックのリソースの実体を引くインターフェース。
type StackResourceAPI interface {
	DescribeStackResource(ctx context.Context, params *cloudformation.DescribeStackResourceInput, optFns ...func(*cloudformation.Options)) (*cloudformation.DescribeStackResourceOutput, error)
}

// HTTPAPI は *apigatewayv2.Client が満たす、HTTP API の設定を読むインターフェース。
type HTTPAPI interface {
	GetApis(ctx context.Context, params *apigatewayv2.GetApisInput, optFns ...func(*apigatewayv2.Options)) (*apigatewayv2.GetApisOutput, error)
	GetRoutes(ctx context.Context, params *apigatewayv2.GetRoutesInput, optFns ...func(*apigatewayv2.Options)) (*apigatewayv2.GetRoutesOutput, error)
	GetStages(ctx context.Context, params *apigatewayv2.GetStagesInput, optFns ...func(*apigatewayv2.Options)) (*apigatewayv2.GetStagesOutput, error)
}

// LambdaAPI は *lambda.Client が満たす、関数の公開設定を読むインターフェース。
type LambdaAPI interface {
	lambda.ListFunctionsAPIClient
	lambda.ListFunctionUrlConfigsAPIClient
	GetPolicy(ctx context.Context, params *lambda.GetPolicyInput, optFns ...func(*lambda.Options)) (*lambda.GetPolicyOutput, error)
}

// checkWakeAPI は、起床 API のルートが spec.Routes だけで、呼び出し制限が template.yaml のとおりであることを確かめる。
func checkWakeAPI(cfn StackResourceAPI, api HTTPAPI, spec endpointSpec) Check {
	const name = "起床 API の設定"
	return Check{Name: name, Run: func(ctx context.Context) ([]Finding, error) {
		apiID, err := resolveAPIID(ctx, cfn, spec)
		if err != nil {
			return nil, err
		}

		routes, err := routeKeys(ctx, api, apiID)
		if err != nil {
			return nil, err
		}
		found := routeFindings(name, routes, spec.Routes)

		stages, err := allStages(ctx, api, apiID)
		if err != nil {
			return found, err
		}
		for _, s := range stages {
			found = append(found, throttlingFindings(name, s, spec)...)
		}
		return found, nil
	}}
}

func routeFindings(check string, routes, want []string) []Finding {
	var found []Finding
	for _, r := range routes {
		if !slices.Contains(want, r) {
			found = append(found, Finding{Check: check, Detail: "想定外のルートがあります: " + r})
		}
	}
	for _, w := range want {
		if !slices.Contains(routes, w) {
			found = append(found, Finding{Check: check, Detail: "ルート " + w + " がありません"})
		}
	}
	return found
}

// throttlingFindings は、ステージの既定の呼び出し制限が spec と同じで、ルートごとの上書きが spec を超えないことを確かめる。
func throttlingFindings(check string, s agv2types.Stage, spec endpointSpec) []Finding {
	stage := aws.ToString(s.StageName)
	var found []Finding

	d := s.DefaultRouteSettings
	if d == nil || aws.ToFloat64(d.ThrottlingRateLimit) != spec.RateLimit || aws.ToInt32(d.ThrottlingBurstLimit) != spec.BurstLimit {
		found = append(found, Finding{Check: check, Detail: fmt.Sprintf(
			"ステージ %s の呼び出し制限が毎秒 %g 回・バースト %d 回になっていません", stage, spec.RateLimit, spec.BurstLimit)})
	}

	for route, rs := range s.RouteSettings {
		if exceeds(rs, spec) {
			found = append(found, Finding{Check: check, Detail: fmt.Sprintf(
				"ステージ %s のルート %s で呼び出し制限が緩められています", stage, route)})
		}
	}
	return found
}

func exceeds(rs agv2types.RouteSettings, spec endpointSpec) bool {
	if rs.ThrottlingRateLimit != nil && *rs.ThrottlingRateLimit > spec.RateLimit {
		return true
	}
	return rs.ThrottlingBurstLimit != nil && *rs.ThrottlingBurstLimit > spec.BurstLimit
}

// checkPublicEntrances は、外から呼べる入口が起床 API だけであることを確かめる。
// 対象はこのリージョンの HTTP / WebSocket API、REST API、Lambda の Function URL、HTTP API から呼ばれる関数のリソースポリシー。
func checkPublicEntrances(cfn StackResourceAPI, api HTTPAPI, rest apigateway.GetRestApisAPIClient, fn LambdaAPI, spec endpointSpec) Check {
	const name = "外から呼べる入口"
	return Check{Name: name, Run: func(ctx context.Context) ([]Finding, error) {
		apiID, err := resolveAPIID(ctx, cfn, spec)
		if err != nil {
			return nil, err
		}

		steps := []func(context.Context) ([]Finding, error){
			func(ctx context.Context) ([]Finding, error) { return unexpectedHTTPAPIs(ctx, name, api, apiID) },
			func(ctx context.Context) ([]Finding, error) { return restAPIs(ctx, name, rest) },
			func(ctx context.Context) ([]Finding, error) { return functionURLs(ctx, name, fn) },
		}
		for _, fnName := range spec.FunctionNames {
			steps = append(steps, func(ctx context.Context) ([]Finding, error) {
				return functionPolicyFindings(ctx, name, fn, fnName, apiID)
			})
		}

		var found []Finding
		for _, step := range steps {
			f, err := step(ctx)
			found = append(found, f...)
			if err != nil {
				return found, err
			}
		}
		return found, nil
	}}
}

func resolveAPIID(ctx context.Context, cfn StackResourceAPI, spec endpointSpec) (string, error) {
	out, err := cfn.DescribeStackResource(ctx, &cloudformation.DescribeStackResourceInput{
		StackName:         aws.String(spec.AppStack),
		LogicalResourceId: aws.String(spec.APILogicalID),
	})
	if err != nil {
		return "", fmt.Errorf("%s の %s を引けません: %w", spec.AppStack, spec.APILogicalID, err)
	}
	if out.StackResourceDetail == nil || aws.ToString(out.StackResourceDetail.PhysicalResourceId) == "" {
		return "", fmt.Errorf("%s の %s の実体がありません", spec.AppStack, spec.APILogicalID)
	}
	return aws.ToString(out.StackResourceDetail.PhysicalResourceId), nil
}

func routeKeys(ctx context.Context, api HTTPAPI, apiID string) ([]string, error) {
	var keys []string
	var token *string
	for {
		out, err := api.GetRoutes(ctx, &apigatewayv2.GetRoutesInput{ApiId: aws.String(apiID), NextToken: token})
		if err != nil {
			return nil, fmt.Errorf("API %s のルートを読めません: %w", apiID, err)
		}
		for _, r := range out.Items {
			keys = append(keys, aws.ToString(r.RouteKey))
		}
		if token = out.NextToken; token == nil {
			return keys, nil
		}
	}
}

func allStages(ctx context.Context, api HTTPAPI, apiID string) ([]agv2types.Stage, error) {
	var stages []agv2types.Stage
	var token *string
	for {
		out, err := api.GetStages(ctx, &apigatewayv2.GetStagesInput{ApiId: aws.String(apiID), NextToken: token})
		if err != nil {
			return nil, fmt.Errorf("API %s のステージを読めません: %w", apiID, err)
		}
		stages = append(stages, out.Items...)
		if token = out.NextToken; token == nil {
			return stages, nil
		}
	}
}

func unexpectedHTTPAPIs(ctx context.Context, check string, api HTTPAPI, wantID string) ([]Finding, error) {
	var found []Finding
	var token *string
	for {
		out, err := api.GetApis(ctx, &apigatewayv2.GetApisInput{NextToken: token})
		if err != nil {
			return found, fmt.Errorf("HTTP API を列挙できません: %w", err)
		}
		for _, a := range out.Items {
			// 停止用 Lambda（cmd/guard）が止めると、既定のエンドポイントが無効になる。止まったままに気づけるよう報告する。
			if aws.ToString(a.ApiId) == wantID && aws.ToBool(a.DisableExecuteApiEndpoint) {
				found = append(found, Finding{Check: check, Detail: fmt.Sprintf(
					"起床 API（%s）の既定のエンドポイントが無効です。自動停止したままの可能性があります（docs/deploy-setup.md 8.3）", aws.ToString(a.ApiId))})
			}
			if aws.ToString(a.ApiId) != wantID {
				found = append(found, Finding{Check: check, Detail: fmt.Sprintf(
					"想定外の API があります: %s（%s）", aws.ToString(a.Name), aws.ToString(a.ApiId))})
			}
		}
		if token = out.NextToken; token == nil {
			return found, nil
		}
	}
}

func restAPIs(ctx context.Context, check string, api apigateway.GetRestApisAPIClient) ([]Finding, error) {
	var found []Finding
	p := apigateway.NewGetRestApisPaginator(api, &apigateway.GetRestApisInput{})
	for p.HasMorePages() {
		page, err := p.NextPage(ctx)
		if err != nil {
			return found, fmt.Errorf("REST API を列挙できません: %w", err)
		}
		for _, a := range page.Items {
			found = append(found, Finding{Check: check, Detail: fmt.Sprintf(
				"想定外の REST API があります: %s（%s）", aws.ToString(a.Name), aws.ToString(a.Id))})
		}
	}
	return found, nil
}

func functionURLs(ctx context.Context, check string, fn LambdaAPI) ([]Finding, error) {
	var found []Finding
	p := lambda.NewListFunctionsPaginator(fn, &lambda.ListFunctionsInput{})
	for p.HasMorePages() {
		page, err := p.NextPage(ctx)
		if err != nil {
			return found, fmt.Errorf("関数を列挙できません: %w", err)
		}
		for _, f := range page.Functions {
			urls, err := functionURLConfigs(ctx, fn, aws.ToString(f.FunctionName))
			if err != nil {
				return found, err
			}
			for _, u := range urls {
				found = append(found, Finding{Check: check, Detail: fmt.Sprintf(
					"関数 %s に Function URL があります: %s（認証 %s）", aws.ToString(f.FunctionName), aws.ToString(u.FunctionUrl), u.AuthType)})
			}
		}
	}
	return found, nil
}

func functionURLConfigs(ctx context.Context, fn lambda.ListFunctionUrlConfigsAPIClient, name string) ([]lambdatypes.FunctionUrlConfig, error) {
	var urls []lambdatypes.FunctionUrlConfig
	p := lambda.NewListFunctionUrlConfigsPaginator(fn, &lambda.ListFunctionUrlConfigsInput{FunctionName: aws.String(name)})
	for p.HasMorePages() {
		page, err := p.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("関数 %s の Function URL を読めません: %w", name, err)
		}
		urls = append(urls, page.FunctionUrlConfigs...)
	}
	return urls, nil
}

func functionPolicyFindings(ctx context.Context, check string, fn LambdaAPI, name, apiID string) ([]Finding, error) {
	out, err := fn.GetPolicy(ctx, &lambda.GetPolicyInput{FunctionName: aws.String(name)})
	var notFound *lambdatypes.ResourceNotFoundException
	if errors.As(err, &notFound) {
		return nil, nil // ポリシーがなければ、どこからも呼べない
	}
	if err != nil {
		return nil, fmt.Errorf("関数 %s のリソースポリシーを読めません: %w", name, err)
	}

	open, err := unexpectedStatements(aws.ToString(out.Policy), apiID)
	if err != nil {
		return nil, fmt.Errorf("関数 %s のリソースポリシーを解釈できません: %w", name, err)
	}

	found := make([]Finding, 0, len(open))
	for _, sid := range open {
		found = append(found, Finding{Check: check, Detail: fmt.Sprintf(
			"関数 %s のリソースポリシーに、起床 API 以外からの呼び出しを許す文 %s があります", name, sid)})
	}
	return found, nil
}
