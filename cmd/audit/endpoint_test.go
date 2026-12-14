package main

import (
	"context"
	"errors"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/apigateway"
	agtypes "github.com/aws/aws-sdk-go-v2/service/apigateway/types"
	"github.com/aws/aws-sdk-go-v2/service/apigatewayv2"
	agv2types "github.com/aws/aws-sdk-go-v2/service/apigatewayv2/types"
	"github.com/aws/aws-sdk-go-v2/service/cloudformation"
	cfntypes "github.com/aws/aws-sdk-go-v2/service/cloudformation/types"
	"github.com/aws/aws-sdk-go-v2/service/lambda"
	lambdatypes "github.com/aws/aws-sdk-go-v2/service/lambda/types"
)

const testAPIID = "abc123"

var testSpec = endpointSpec{
	AppStack:      "lazy-home",
	APILogicalID:  "WakeHttpApi",
	Routes:        []string{"POST /wake", "POST /schedule"},
	RateLimit:     1,
	BurstLimit:    5,
	FunctionNames: []string{"lazy-home-wake", "lazy-home-schedule"},
}

type fakeStackResource struct {
	err error
}

func (f fakeStackResource) DescribeStackResource(context.Context, *cloudformation.DescribeStackResourceInput, ...func(*cloudformation.Options)) (*cloudformation.DescribeStackResourceOutput, error) {
	if f.err != nil {
		return nil, f.err
	}
	return &cloudformation.DescribeStackResourceOutput{
		StackResourceDetail: &cfntypes.StackResourceDetail{PhysicalResourceId: aws.String(testAPIID)},
	}, nil
}

type fakeHTTPAPI struct {
	apis      []agv2types.Api
	routes    []agv2types.Route
	stages    []agv2types.Stage
	routesErr error
	stagesErr error
	apisErr   error
}

func (f fakeHTTPAPI) GetApis(context.Context, *apigatewayv2.GetApisInput, ...func(*apigatewayv2.Options)) (*apigatewayv2.GetApisOutput, error) {
	return &apigatewayv2.GetApisOutput{Items: f.apis}, f.apisErr
}

func (f fakeHTTPAPI) GetRoutes(context.Context, *apigatewayv2.GetRoutesInput, ...func(*apigatewayv2.Options)) (*apigatewayv2.GetRoutesOutput, error) {
	return &apigatewayv2.GetRoutesOutput{Items: f.routes}, f.routesErr
}

func (f fakeHTTPAPI) GetStages(context.Context, *apigatewayv2.GetStagesInput, ...func(*apigatewayv2.Options)) (*apigatewayv2.GetStagesOutput, error) {
	return &apigatewayv2.GetStagesOutput{Items: f.stages}, f.stagesErr
}

type fakeRestAPI struct {
	apis []agtypes.RestApi
	err  error
}

func (f fakeRestAPI) GetRestApis(context.Context, *apigateway.GetRestApisInput, ...func(*apigateway.Options)) (*apigateway.GetRestApisOutput, error) {
	return &apigateway.GetRestApisOutput{Items: f.apis}, f.err
}

type fakeLambda struct {
	functions []string
	urls      map[string][]lambdatypes.FunctionUrlConfig
	policy    *string
	policyErr error
	listErr   error
}

func (f fakeLambda) ListFunctions(context.Context, *lambda.ListFunctionsInput, ...func(*lambda.Options)) (*lambda.ListFunctionsOutput, error) {
	fns := make([]lambdatypes.FunctionConfiguration, 0, len(f.functions))
	for _, name := range f.functions {
		fns = append(fns, lambdatypes.FunctionConfiguration{FunctionName: aws.String(name)})
	}
	return &lambda.ListFunctionsOutput{Functions: fns}, f.listErr
}

func (f fakeLambda) ListFunctionUrlConfigs(_ context.Context, in *lambda.ListFunctionUrlConfigsInput, _ ...func(*lambda.Options)) (*lambda.ListFunctionUrlConfigsOutput, error) {
	return &lambda.ListFunctionUrlConfigsOutput{FunctionUrlConfigs: f.urls[aws.ToString(in.FunctionName)]}, nil
}

func (f fakeLambda) GetPolicy(context.Context, *lambda.GetPolicyInput, ...func(*lambda.Options)) (*lambda.GetPolicyOutput, error) {
	return &lambda.GetPolicyOutput{Policy: f.policy}, f.policyErr
}

func route(key string) agv2types.Route {
	return agv2types.Route{RouteKey: aws.String(key)}
}

func stage(name string, rate float64, burst int32, overrides map[string]agv2types.RouteSettings) agv2types.Stage {
	return agv2types.Stage{
		StageName:            aws.String(name),
		DefaultRouteSettings: &agv2types.RouteSettings{ThrottlingRateLimit: aws.Float64(rate), ThrottlingBurstLimit: aws.Int32(burst)},
		RouteSettings:        overrides,
	}
}

func TestCheckWakeAPI(t *testing.T) {
	t.Parallel()

	goodRoutes := []agv2types.Route{route("POST /wake"), route("POST /schedule")}
	goodStages := []agv2types.Stage{stage("$default", 1, 5, nil)}

	tests := []struct {
		name    string
		cfn     fakeStackResource
		api     fakeHTTPAPI
		want    []string
		wantErr bool
	}{
		{
			name: "matches the template",
			api:  fakeHTTPAPI{routes: goodRoutes, stages: goodStages},
		},
		{
			name: "extra route",
			api:  fakeHTTPAPI{routes: append(goodRoutes, route("ANY /{proxy+}")), stages: goodStages},
			want: []string{"ANY /{proxy+}"},
		},
		{
			name: "missing route",
			api:  fakeHTTPAPI{stages: goodStages},
			want: []string{"POST /wake", "POST /schedule"},
		},
		{
			name: "missing schedule route",
			api:  fakeHTTPAPI{routes: []agv2types.Route{route("POST /wake")}, stages: goodStages},
			want: []string{"POST /schedule"},
		},
		{
			name: "throttling loosened",
			api:  fakeHTTPAPI{routes: goodRoutes, stages: []agv2types.Stage{stage("$default", 100, 5, nil)}},
			want: []string{"$default"},
		},
		{
			name: "throttling missing",
			api:  fakeHTTPAPI{routes: goodRoutes, stages: []agv2types.Stage{{StageName: aws.String("$default")}}},
			want: []string{"$default"},
		},
		{
			name: "route override loosens throttling",
			api: fakeHTTPAPI{routes: goodRoutes, stages: []agv2types.Stage{stage("$default", 1, 5, map[string]agv2types.RouteSettings{
				"POST /wake": {ThrottlingRateLimit: aws.Float64(50), ThrottlingBurstLimit: aws.Int32(5)},
			})}},
			want: []string{"POST /wake"},
		},
		{
			name: "route override that keeps the limits is fine",
			api: fakeHTTPAPI{routes: goodRoutes, stages: []agv2types.Stage{stage("$default", 1, 5, map[string]agv2types.RouteSettings{
				"POST /wake": {DetailedMetricsEnabled: aws.Bool(true)},
			})}},
		},
		{
			name:    "cannot resolve the API",
			cfn:     fakeStackResource{err: errors.New("boom")},
			wantErr: true,
		},
		{
			name:    "routes error",
			api:     fakeHTTPAPI{routesErr: errors.New("boom")},
			wantErr: true,
		},
		{
			name:    "stages error",
			api:     fakeHTTPAPI{routes: goodRoutes, stagesErr: errors.New("boom")},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, err := checkWakeAPI(tt.cfn, tt.api, testSpec).Run(context.Background())

			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			assertDetailsContain(t, got, tt.want...)
		})
	}
}

const goodPolicy = `{"Version":"2012-10-17","Statement":[{"Sid":"x","Effect":"Allow",
"Principal":{"Service":"apigateway.amazonaws.com"},"Action":"lambda:InvokeFunction",
"Resource":"arn:aws:lambda:ap-northeast-1:111122223333:function:lazy-home-wake",
"Condition":{"ArnLike":{"AWS:SourceArn":"arn:aws:execute-api:ap-northeast-1:111122223333:abc123/*/POST/wake"}}}]}`

func TestCheckPublicEntrances(t *testing.T) {
	t.Parallel()

	ourAPI := []agv2types.Api{{ApiId: aws.String(testAPIID), Name: aws.String("lazy-home")}}
	ourLambda := fakeLambda{functions: []string{"lazy-home-wake"}, policy: aws.String(goodPolicy)}

	tests := []struct {
		name    string
		api     fakeHTTPAPI
		rest    fakeRestAPI
		lambda  fakeLambda
		want    []string
		wantErr bool
	}{
		{
			name:   "only the wake API",
			api:    fakeHTTPAPI{apis: ourAPI},
			lambda: ourLambda,
		},
		{
			name:   "unexpected HTTP API",
			api:    fakeHTTPAPI{apis: append([]agv2types.Api{{ApiId: aws.String("old1"), Name: aws.String("legacy")}}, ourAPI...)},
			lambda: ourLambda,
			want:   []string{"legacy"},
		},
		{
			name:   "wake API endpoint disabled by the guard (auto-stopped)",
			api:    fakeHTTPAPI{apis: []agv2types.Api{{ApiId: aws.String(testAPIID), Name: aws.String("lazy-home"), DisableExecuteApiEndpoint: aws.Bool(true)}}},
			lambda: ourLambda,
			want:   []string{"自動停止"},
		},
		{
			name:   "unexpected REST API",
			api:    fakeHTTPAPI{apis: ourAPI},
			rest:   fakeRestAPI{apis: []agtypes.RestApi{{Id: aws.String("r1"), Name: aws.String("old-rest")}}},
			lambda: ourLambda,
			want:   []string{"old-rest"},
		},
		{
			name: "function URL on any function",
			api:  fakeHTTPAPI{apis: ourAPI},
			lambda: fakeLambda{
				functions: []string{"lazy-home-wake", "other"},
				urls: map[string][]lambdatypes.FunctionUrlConfig{
					"other": {{FunctionUrl: aws.String("https://x.lambda-url.aws/"), AuthType: lambdatypes.FunctionUrlAuthTypeNone}},
				},
				policy: aws.String(goodPolicy),
			},
			want: []string{"other"},
		},
		{
			name: "policy allows anyone",
			api:  fakeHTTPAPI{apis: ourAPI},
			lambda: fakeLambda{functions: []string{"lazy-home-wake"}, policy: aws.String(
				`{"Statement":[{"Sid":"open","Effect":"Allow","Principal":"*","Action":"lambda:InvokeFunction"}]}`)},
			want: []string{"lazy-home-wake のリソースポリシーに、起床 API 以外からの呼び出しを許す文 open", "lazy-home-schedule のリソースポリシーに、起床 API 以外からの呼び出しを許す文 open"},
		},
		{
			name: "policy allows API Gateway without restricting the API",
			api:  fakeHTTPAPI{apis: ourAPI},
			lambda: fakeLambda{functions: []string{"lazy-home-wake"}, policy: aws.String(
				`{"Statement":[{"Sid":"any-api","Effect":"Allow","Principal":{"Service":"apigateway.amazonaws.com"},"Action":"lambda:InvokeFunction"}]}`)},
			want: []string{"lazy-home-wake のリソースポリシーに、起床 API 以外からの呼び出しを許す文 any-api", "lazy-home-schedule のリソースポリシーに、起床 API 以外からの呼び出しを許す文 any-api"},
		},
		{
			name: "policy allows another account",
			api:  fakeHTTPAPI{apis: ourAPI},
			lambda: fakeLambda{functions: []string{"lazy-home-wake"}, policy: aws.String(
				`{"Statement":[{"Sid":"acct","Effect":"Allow","Principal":{"AWS":"arn:aws:iam::999999999999:root"},"Action":"lambda:InvokeFunction"}]}`)},
			want: []string{"lazy-home-wake のリソースポリシーに、起床 API 以外からの呼び出しを許す文 acct", "lazy-home-schedule のリソースポリシーに、起床 API 以外からの呼び出しを許す文 acct"},
		},
		{
			name: "deny statements are ignored",
			api:  fakeHTTPAPI{apis: ourAPI},
			lambda: fakeLambda{functions: []string{"lazy-home-wake"}, policy: aws.String(
				`{"Statement":[{"Sid":"deny","Effect":"Deny","Principal":"*","Action":"lambda:InvokeFunction"}]}`)},
		},
		{
			name: "function without any policy",
			api:  fakeHTTPAPI{apis: ourAPI},
			lambda: fakeLambda{functions: []string{"lazy-home-wake"},
				policyErr: &lambdatypes.ResourceNotFoundException{Message: aws.String("no policy")}},
		},
		{
			name:    "broken policy JSON",
			api:     fakeHTTPAPI{apis: ourAPI},
			lambda:  fakeLambda{functions: []string{"lazy-home-wake"}, policy: aws.String("{")},
			wantErr: true,
		},
		{
			name:    "get policy error",
			api:     fakeHTTPAPI{apis: ourAPI},
			lambda:  fakeLambda{functions: []string{"lazy-home-wake"}, policyErr: errors.New("boom")},
			wantErr: true,
		},
		{
			name:    "get APIs error",
			api:     fakeHTTPAPI{apisErr: errors.New("boom")},
			lambda:  ourLambda,
			wantErr: true,
		},
		{
			name:    "get REST APIs error",
			api:     fakeHTTPAPI{apis: ourAPI},
			rest:    fakeRestAPI{err: errors.New("boom")},
			lambda:  ourLambda,
			wantErr: true,
		},
		{
			name:    "list functions error",
			api:     fakeHTTPAPI{apis: ourAPI},
			lambda:  fakeLambda{listErr: errors.New("boom")},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, err := checkPublicEntrances(fakeStackResource{}, tt.api, tt.rest, tt.lambda, testSpec).Run(context.Background())

			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			assertDetailsContain(t, got, tt.want...)
		})
	}
}
