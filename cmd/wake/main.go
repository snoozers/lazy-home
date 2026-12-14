// Command wake は起床 API（POST /wake）の Lambda ハンドラ。
// 仕様は docs/requirements.md「7. 起床 API（A-2）と起床前のエアコンの仕様」。
// ロジック本体は handler.go、設定の読み込みは internal/config に置き、
// main はクライアントやローダーの配線だけを行う。
package main

import (
	"context"
	"log/slog"
	"os"

	"github.com/aws/aws-lambda-go/lambda"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/ssm"

	"github.com/snoozers/lazy-home/internal/config"
	"github.com/snoozers/lazy-home/internal/line"
	"github.com/snoozers/lazy-home/internal/switchbot"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))

	awsCfg, err := awsconfig.LoadDefaultConfig(context.Background())
	if err != nil {
		logger.Error("wake: AWS 設定の初期化に失敗しました", "error", err.Error())
		os.Exit(1)
	}

	loader := config.NewSSMLoader(ssm.NewFromConfig(awsCfg))

	handler := NewHandler(
		loader,
		func(cfg config.Config) SceneExecutor {
			return switchbot.NewClient(cfg.SwitchBotToken, cfg.SwitchBotSecret)
		},
		func(cfg config.Config) Notifier {
			return line.NewClient(cfg.LineChannelAccessToken)
		},
		logger,
	)

	lambda.Start(handler.Handle)
}
