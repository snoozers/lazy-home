package config

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ssm"
)

// GetParametersAPI は *ssm.Client が満たす最小限のインターフェース。テストでの差し替えに使う。
type GetParametersAPI interface {
	GetParameters(ctx context.Context, params *ssm.GetParametersInput, optFns ...func(*ssm.Options)) (*ssm.GetParametersOutput, error)
}

// requiredParamNames は Load が SSM から読み込む必須のパラメータ名の一覧。
var requiredParamNames = []string{
	ParamWakeToken,
	ParamSwitchBotToken,
	ParamSwitchBotSecret,
	ParamSwitchBotCurtainScene,
	ParamLineChannelAccessToken,
	ParamLineUserID,
}

// optionalParamNames は登録されていなくても失敗にしないパラメータ名の一覧（エアコン用）。
var optionalParamNames = []string{
	ParamSwitchBotAirConditioner,
	ParamSwitchBotThermometer,
}

// SSMLoader は SSM Parameter Store（SecureString）から Config を読み込む。
type SSMLoader struct {
	client GetParametersAPI
}

// NewSSMLoader は SSMLoader を生成する。
func NewSSMLoader(client GetParametersAPI) *SSMLoader {
	return &SSMLoader{client: client}
}

// Load は SSM から必須と任意のパラメータをまとめて取得し Config を組み立てる。
// 任意のパラメータ（エアコン用）は、登録されていなくても失敗にしない。
//
// 失敗しても、取得できた範囲の値は Config に詰めて返す
// （呼び出し側が LINE 通知だけでも試みられるようにするため）。
func (l *SSMLoader) Load(ctx context.Context) (Config, error) {
	out, err := l.client.GetParameters(ctx, &ssm.GetParametersInput{
		Names:          append(append([]string{}, requiredParamNames...), optionalParamNames...),
		WithDecryption: aws.Bool(true),
	})
	if err != nil {
		return Config{}, fmt.Errorf("config: SSM からの取得に失敗しました: %w", err)
	}

	cfg := buildConfig(out)

	if n := countRequired(out.InvalidParameters); n > 0 {
		return cfg, fmt.Errorf("config: 取得できないパラメータが %d 件あります", n)
	}

	if missing := cfg.missingParamNames(); len(missing) > 0 {
		return cfg, fmt.Errorf("config: 値が空のパラメータがあります: %s", strings.Join(missing, ", "))
	}

	return cfg, nil
}

// countRequired は names のうち必須のパラメータの数を返す。
func countRequired(names []string) int {
	n := 0
	for _, name := range names {
		if slices.Contains(requiredParamNames, name) {
			n++
		}
	}
	return n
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

		SwitchBotAirConditionerID: values[ParamSwitchBotAirConditioner],
		SwitchBotThermometerID:    values[ParamSwitchBotThermometer],
	}
}
