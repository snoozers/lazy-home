// Command schedule は起床時刻の受付（POST /schedule）の Lambda ハンドラ。
// 就寝時の iPhone のショートカットから起床時刻を受け取り、起床前のエアコンの予約を EventBridge Scheduler に置く。
// 仕様は docs/requirements.md「7.5 起床時刻の受付」「7.6 予約の優先順位と冪等性」。
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"time"

	"github.com/aws/aws-lambda-go/lambda"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/scheduler"
	"github.com/aws/aws-sdk-go-v2/service/ssm"

	"github.com/snoozers/lazy-home/internal/config"
	"github.com/snoozers/lazy-home/internal/line"
	"github.com/snoozers/lazy-home/internal/reservation"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))

	settings, timing, err := settingsFromEnv(os.Getenv)
	if err != nil {
		logger.Error("schedule: 環境変数が不正です", "error", err.Error())
		os.Exit(1)
	}

	awsCfg, err := awsconfig.LoadDefaultConfig(context.Background())
	if err != nil {
		logger.Error("schedule: AWS 設定の初期化に失敗しました", "error", err.Error())
		os.Exit(1)
	}

	handler := NewHandler(
		config.NewSSMLoader(ssm.NewFromConfig(awsCfg)),
		reservation.NewSchedulerStore(scheduler.NewFromConfig(awsCfg), settings),
		func(cfg config.Config) Notifier { return line.NewClient(cfg.LineChannelAccessToken) },
		timing,
		time.Now,
		logger,
	)
	lambda.Start(handler.Handle)
}

// settingsFromEnv は template.yaml が渡す環境変数から、予約の置き場所と時刻の決め方を読む。
func settingsFromEnv(getenv func(string) string) (reservation.StoreSettings, Timing, error) {
	settings := reservation.StoreSettings{
		GroupName:    getenv("SCHEDULE_GROUP_NAME"),
		ScheduleName: getenv("SCHEDULE_NAME"),
		TargetArn:    getenv("AIRCON_FUNCTION_ARN"),
		RoleArn:      getenv("SCHEDULER_ROLE_ARN"),
	}
	for name, v := range map[string]string{
		"SCHEDULE_GROUP_NAME": settings.GroupName, "SCHEDULE_NAME": settings.ScheduleName,
		"AIRCON_FUNCTION_ARN": settings.TargetArn, "SCHEDULER_ROLE_ARN": settings.RoleArn,
	} {
		if v == "" {
			return reservation.StoreSettings{}, Timing{}, fmt.Errorf("%s が空です", name)
		}
	}

	window, err := minutesFromEnv(getenv, "WAKE_WINDOW_MINUTES")
	if err != nil {
		return reservation.StoreSettings{}, Timing{}, err
	}
	lead, err := minutesFromEnv(getenv, "AIRCON_LEAD_MINUTES")
	if err != nil {
		return reservation.StoreSettings{}, Timing{}, err
	}
	return settings, Timing{WakeWindow: window, Lead: lead}, nil
}

// maxMinutes は分で受け取る値の上限（起床時刻の 1 日前より前にはしない）。
const maxMinutes = 24 * 60

func minutesFromEnv(getenv func(string) string, name string) (time.Duration, error) {
	n, err := strconv.Atoi(getenv(name))
	if err != nil || n < 0 || n > maxMinutes {
		return 0, fmt.Errorf("%s は 0〜%d の整数（分）にしてください", name, maxMinutes)
	}
	return time.Duration(n) * time.Minute, nil
}
