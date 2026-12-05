package main

import (
	"fmt"
	"strings"
)

// 停止用 Lambda の設定を受け取る環境変数名（template.yaml の GuardFunction で設定する）。
const (
	envWakeFunctionName = "WAKE_FUNCTION_NAME"
	envWakeAPIID        = "WAKE_API_ID"
	envStopAlarmName    = "STOP_ALARM_NAME"
)

// Settings は停止の対象と、停止のきっかけにするアラームの名前。秘密は含まない。
type Settings struct {
	WakeFunctionName string
	WakeAPIID        string
	StopAlarmName    string
}

// SettingsFromEnv は環境変数から Settings を読み込む。足りない変数があればその名前を並べてエラーにする。
func SettingsFromEnv(getenv func(string) string) (Settings, error) {
	s := Settings{
		WakeFunctionName: getenv(envWakeFunctionName),
		WakeAPIID:        getenv(envWakeAPIID),
		StopAlarmName:    getenv(envStopAlarmName),
	}

	var missing []string
	for _, f := range []struct {
		name  string
		value string
	}{
		{envWakeFunctionName, s.WakeFunctionName},
		{envWakeAPIID, s.WakeAPIID},
		{envStopAlarmName, s.StopAlarmName},
	} {
		if f.value == "" {
			missing = append(missing, f.name)
		}
	}
	if len(missing) > 0 {
		return Settings{}, fmt.Errorf("guard: 環境変数が設定されていません: %s", strings.Join(missing, ", "))
	}

	return s, nil
}
