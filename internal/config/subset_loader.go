package config

import (
	"context"
	"fmt"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ssm"
)

// scheduleParamNames は LoadSchedule が読むパラメータ。起床時刻の受付（cmd/schedule）が使う。
var scheduleParamNames = []string{
	ParamScheduleToken,
	ParamLineChannelAccessToken,
	ParamLineUserID,
}

// airconParamNames は LoadAircon が読むパラメータ。起床前のエアコン（cmd/aircon）が使う。
var airconParamNames = []string{
	ParamSwitchBotToken,
	ParamSwitchBotSecret,
	ParamSwitchBotAirConditioner,
	ParamSwitchBotThermometer,
	ParamLineChannelAccessToken,
	ParamLineUserID,
}

// LoadSchedule は起床時刻の受付に要るパラメータ（合言葉と LINE）だけを読み込む。
// 失敗しても、取得できた範囲の値は詰めて返す（LINE の通知だけでも試みられるように）。
func (l *SSMLoader) LoadSchedule(ctx context.Context) (Config, error) {
	return l.loadSubset(ctx, scheduleParamNames)
}

// LoadAircon はエアコンの操作に要るパラメータ（SwitchBot と LINE）だけを読み込む。
// 失敗しても、取得できた範囲の値は詰めて返す。
func (l *SSMLoader) LoadAircon(ctx context.Context) (Config, error) {
	return l.loadSubset(ctx, airconParamNames)
}

// loadSubset は names のパラメータだけを読み込み、すべて揃っていなければエラーを返す。
func (l *SSMLoader) loadSubset(ctx context.Context, names []string) (Config, error) {
	out, err := l.client.GetParameters(ctx, &ssm.GetParametersInput{
		Names:          names,
		WithDecryption: aws.Bool(true),
	})
	if err != nil {
		return Config{}, fmt.Errorf("config: SSM からの取得に失敗しました: %w", err)
	}

	cfg := buildConfig(out)

	if len(out.InvalidParameters) > 0 {
		return cfg, fmt.Errorf("config: 取得できないパラメータがあります: %s", strings.Join(out.InvalidParameters, ", "))
	}

	values := make(map[string]bool, len(out.Parameters))
	for _, p := range out.Parameters {
		if p.Name != nil && aws.ToString(p.Value) != "" {
			values[*p.Name] = true
		}
	}
	var missing []string
	for _, name := range names {
		if !values[name] {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		return cfg, fmt.Errorf("config: 値が空のパラメータがあります: %s", strings.Join(missing, ", "))
	}
	return cfg, nil
}
