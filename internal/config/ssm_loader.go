package config

import (
	"context"
	"fmt"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ssm"
)

// GetParametersAPI は *ssm.Client が満たす最小限のインターフェース。テストでの差し替えに使う。
type GetParametersAPI interface {
	GetParameters(ctx context.Context, params *ssm.GetParametersInput, optFns ...func(*ssm.Options)) (*ssm.GetParametersOutput, error)
}

// paramNames は Load が SSM から読み込むパラメータ名の一覧。
var paramNames = []string{
	ParamWakeToken,
	ParamSwitchBotToken,
	ParamSwitchBotSecret,
	ParamSwitchBotCurtainScene,
	ParamLineChannelAccessToken,
	ParamLineUserID,
}

// SSMLoader は SSM Parameter Store（SecureString）から Config を読み込む。
type SSMLoader struct {
	client GetParametersAPI
}

// NewSSMLoader は SSMLoader を生成する。
func NewSSMLoader(client GetParametersAPI) *SSMLoader {
	return &SSMLoader{client: client}
}

// Load は SSM から 6 つのパラメータをまとめて取得し Config を組み立てる。
//
// 失敗しても、取得できた範囲の値は Config に詰めて返す
// （呼び出し側が LINE 通知だけでも試みられるようにするため）。
func (l *SSMLoader) Load(ctx context.Context) (Config, error) {
	out, err := l.client.GetParameters(ctx, &ssm.GetParametersInput{
		Names:          paramNames,
		WithDecryption: aws.Bool(true),
	})
	if err != nil {
		return Config{}, fmt.Errorf("config: SSM からの取得に失敗しました: %w", err)
	}

	cfg := buildConfig(out)

	if len(out.InvalidParameters) > 0 {
		return cfg, fmt.Errorf("config: 取得できないパラメータが %d 件あります", len(out.InvalidParameters))
	}

	if missing := cfg.missingParamNames(); len(missing) > 0 {
		return cfg, fmt.Errorf("config: 値が空のパラメータがあります: %s", strings.Join(missing, ", "))
	}

	return cfg, nil
}

func buildConfig(out *ssm.GetParametersOutput) Config {
	values := make(map[string]string, len(out.Parameters))
	for _, p := range out.Parameters {
		if p.Name == nil || p.Value == nil {
			continue
		}
		values[*p.Name] = *p.Value
	}

	return Config{
		WakeToken:               values[ParamWakeToken],
		SwitchBotToken:          values[ParamSwitchBotToken],
		SwitchBotSecret:         values[ParamSwitchBotSecret],
		SwitchBotCurtainSceneID: values[ParamSwitchBotCurtainScene],
		LineChannelAccessToken:  values[ParamLineChannelAccessToken],
		LineUserID:              values[ParamLineUserID],

		ScheduleToken:             values[ParamScheduleToken],
		SwitchBotAirConditionerID: values[ParamSwitchBotAirConditioner],
		SwitchBotThermometerID:    values[ParamSwitchBotThermometer],
	}
}
