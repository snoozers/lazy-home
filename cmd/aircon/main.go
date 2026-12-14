// Command aircon は起床前のエアコンの Lambda ハンドラ。EventBridge Scheduler から予約の時刻に呼ばれ、
// 季節と室内の温度・湿度から、冷房・暖房をつけるかを決める。
// 仕様は docs/requirements.md「7.7 起床前のエアコンの判定」。
package main

import (
	"context"
	"log/slog"
	"os"
	"time"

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
		logger.Error("aircon: AWS 設定の初期化に失敗しました", "error", err.Error())
		os.Exit(1)
	}

	handler := NewHandler(
		config.NewSSMLoader(ssm.NewFromConfig(awsCfg)),
		func(cfg config.Config) AirConditioner {
			return switchbot.NewClient(cfg.SwitchBotToken, cfg.SwitchBotSecret)
		},
		func(cfg config.Config) Notifier { return line.NewClient(cfg.LineChannelAccessToken) },
		time.Now,
		logger,
	)
	lambda.Start(handler.Handle)
}
