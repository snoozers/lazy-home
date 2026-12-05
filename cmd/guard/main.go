// Command guard は攻撃を検知したときの停止用 Lambda。SNS トピック lazy-home-alerts を購読する。
// 仕様は docs/requirements.md「8. 攻撃の検知と対処」。
// ロジック本体は handler.go に置き、main はクライアントやローダーの配線だけを行う。
package main

import (
	"context"
	"log/slog"
	"os"

	awslambda "github.com/aws/aws-lambda-go/lambda"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/apigatewayv2"
	"github.com/aws/aws-sdk-go-v2/service/lambda"
	"github.com/aws/aws-sdk-go-v2/service/ssm"

	"github.com/snoozers/lazy-home/internal/config"
	"github.com/snoozers/lazy-home/internal/line"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))

	settings, err := SettingsFromEnv(os.Getenv)
	if err != nil {
		logger.Error("guard: 設定が足りません", "error", err.Error())
		os.Exit(1)
	}

	awsCfg, err := awsconfig.LoadDefaultConfig(context.Background())
	if err != nil {
		logger.Error("guard: AWS 設定の初期化に失敗しました", "error", err.Error())
		os.Exit(1)
	}

	handler := NewHandler(
		settings,
		lambda.NewFromConfig(awsCfg),
		apigatewayv2.NewFromConfig(awsCfg),
		config.NewSSMLoader(ssm.NewFromConfig(awsCfg)),
		func(cfg config.Config) Notifier {
			return line.NewClient(cfg.LineChannelAccessToken)
		},
		logger,
	)

	awslambda.Start(handler.Handle)
}
