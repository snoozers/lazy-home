// Package config は起床 API（cmd/wake）が使う設定を SSM Parameter Store から読み込む。
// 仕様は docs/requirements.md「7.3 秘密の置き場所」。
package config

// SSM Parameter Store のパラメータ名（仕様 7.3）。
const (
	ParamWakeToken              = "/lazy-home/wake/token"       //nolint:gosec // SSM パラメータ名（パス）であり秘密の値そのものではない
	ParamSwitchBotToken         = "/lazy-home/switchbot/token"  //nolint:gosec // 同上
	ParamSwitchBotSecret        = "/lazy-home/switchbot/secret" //nolint:gosec // 同上
	ParamSwitchBotCurtainScene  = "/lazy-home/switchbot/curtain-open-scene-id"
	ParamLineChannelAccessToken = "/lazy-home/line/channel-access-token" //nolint:gosec // SSM パラメータ名（パス）であり秘密の値そのものではない
	ParamLineUserID             = "/lazy-home/line/user-id"

	// エアコンの操作に使うデバイス ID（仕様 7.3）。任意で、どちらかが無ければエアコンは操作しない。
	ParamSwitchBotAirConditioner = "/lazy-home/switchbot/aircon-device-id"
	ParamSwitchBotThermometer    = "/lazy-home/switchbot/thermometer-device-id"
)

// Config は起床 API が動作するために必要な設定値。
type Config struct {
	WakeToken               string
	SwitchBotToken          string
	SwitchBotSecret         string
	SwitchBotCurtainSceneID string
	LineChannelAccessToken  string
	LineUserID              string

	// 以下は任意。空ならエアコンを操作しない。
	SwitchBotAirConditionerID string
	SwitchBotThermometerID    string
}

// HasAirConditioner はエアコンの操作に必要なデバイス ID が両方揃っているかどうかを返す。
func (c Config) HasAirConditioner() bool {
	return c.SwitchBotAirConditionerID != "" && c.SwitchBotThermometerID != ""
}

// HasLineCredentials は LINE 通知に必要な値が両方揃っているかどうかを返す。
// 設定の読み込みが一部失敗していても、通知を試みられるかの判定に使う。
func (c Config) HasLineCredentials() bool {
	return c.LineChannelAccessToken != "" && c.LineUserID != ""
}

// missingParamNames は値が空の必須パラメータ名を返す（ログに値そのものは含めない）。
func (c Config) missingParamNames() []string {
	var missing []string
	for _, f := range []struct {
		name  string
		value string
	}{
		{ParamWakeToken, c.WakeToken},
		{ParamSwitchBotToken, c.SwitchBotToken},
		{ParamSwitchBotSecret, c.SwitchBotSecret},
		{ParamSwitchBotCurtainScene, c.SwitchBotCurtainSceneID},
		{ParamLineChannelAccessToken, c.LineChannelAccessToken},
		{ParamLineUserID, c.LineUserID},
	} {
		if f.value == "" {
			missing = append(missing, f.name)
		}
	}
	return missing
}
