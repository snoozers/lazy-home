// Command audit は lazy-home の AWS アカウントの設定を読み取りだけで確かめる（定期セキュリティチェックの領域 G・H）。
// 週 1 回 .github/workflows/security.yml から監査用ロールで実行し、手元では make audit で実行する。
// 仕組みの全体と、問題が見つかったときの対応は docs/security-checks.md。
//
// 標準出力に結果を書き、問題がなければ終了コード 0、あれば 1、実行の準備に失敗したら 2 を返す。
// 既定では件数だけを書く（リポジトリが public で、Actions のログは誰でも読めるため）。詳細は -detail で出す。
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/accessanalyzer"
	"github.com/aws/aws-sdk-go-v2/service/apigateway"
	"github.com/aws/aws-sdk-go-v2/service/apigatewayv2"
	"github.com/aws/aws-sdk-go-v2/service/cloudformation"
	"github.com/aws/aws-sdk-go-v2/service/cloudtrail"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	"github.com/aws/aws-sdk-go-v2/service/lambda"
)

const (
	exitOK       = 0
	exitFindings = 1
	exitSetup    = 2

	// 監査全体の上限。ドリフト検出の待ち時間（3 スタック × 最大 3 分）に、ほかのチェックの分の余裕を足す。
	auditTimeout = 10 * time.Minute
	// ドリフト検出の状態を確かめる間隔と回数（最大 3 分待つ）。
	driftPollInterval = 5 * time.Second
	driftMaxPolls     = 36
)

// driftStacks はドリフトを確かめるスタック。docs/deploy-setup.md の 3 つのスタックと合わせる。
var driftStacks = []string{"lazy-home", "lazy-home-bootstrap", "lazy-home-iam-roles"}

// wakeSpec は起床 API のあるべき設定。template.yaml と合わせる。
var wakeSpec = endpointSpec{
	AppStack:      "lazy-home",
	APILogicalID:  "WakeHttpApi",
	Routes:        []string{"POST /wake", "POST /schedule"},
	RateLimit:     1,
	BurstLimit:    5,
	FunctionNames: []string{"lazy-home-wake", "lazy-home-schedule"},
}

func main() {
	detail := flag.Bool("detail", false, "見つかった問題の詳細を出す（手元で確かめるときだけ使う。CI では使わない）")
	flag.Parse()
	os.Exit(run(*detail))
}

func run(detail bool) int {
	ctx, cancel := context.WithTimeout(context.Background(), auditTimeout)
	defer cancel()

	cfg, err := awsconfig.LoadDefaultConfig(ctx)
	if err != nil {
		// 詳細はアカウントの情報を含みうるので、-detail のときだけ出す。
		fmt.Fprintln(os.Stderr, "audit: AWS 設定の初期化に失敗しました")
		if detail {
			fmt.Fprintln(os.Stderr, err)
		}
		return exitSetup
	}

	cfn := cloudformation.NewFromConfig(cfg)
	iamClient := iam.NewFromConfig(cfg)
	httpAPI := apigatewayv2.NewFromConfig(cfg)
	checks := []Check{
		checkRootAccount(iamClient),
		checkAccessKeys(iamClient),
		checkCloudTrail(cloudtrail.NewFromConfig(cfg)),
		checkAccessAnalyzer(accessanalyzer.NewFromConfig(cfg)),
		checkWakeAPI(cfn, httpAPI, wakeSpec),
		checkPublicEntrances(cfn, httpAPI, apigateway.NewFromConfig(cfg), lambda.NewFromConfig(cfg), wakeSpec),
		// 時間のかかるドリフト検出（スタックごとに最大 3 分）は最後に回し、ほかのチェックの時間を削らない。
		checkDrift(cfn, driftStacks, driftPollInterval, driftMaxPolls),
	}

	findings := runChecks(ctx, checks)
	if detail {
		fmt.Print(renderDetail(findings))
	} else {
		fmt.Print(renderSummary(findings))
	}

	if len(findings) > 0 {
		return exitFindings
	}
	return exitOK
}
