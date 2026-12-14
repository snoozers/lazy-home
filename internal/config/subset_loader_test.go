package config_test

import (
	"context"
	"slices"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/ssm"
	"github.com/aws/aws-sdk-go-v2/service/ssm/types"

	"github.com/snoozers/lazy-home/internal/config"
)

func TestSSMLoader_LoadSchedule_ReadsOnlyScheduleParameters(t *testing.T) {
	t.Parallel()

	// Arrange
	fake := &capturingGetParametersAPI{output: &ssm.GetParametersOutput{Parameters: []types.Parameter{
		param(config.ParamScheduleToken, "dummy-schedule-token"),
		param(config.ParamLineChannelAccessToken, testLineToken),
		param(config.ParamLineUserID, testLineUserID),
	}}}

	// Act
	cfg, err := config.NewSSMLoader(fake).LoadSchedule(context.Background())

	// Assert
	if err != nil {
		t.Fatalf("LoadSchedule() error = %v", err)
	}
	want := config.Config{ScheduleToken: "dummy-schedule-token", LineChannelAccessToken: testLineToken, LineUserID: testLineUserID}
	if cfg != want {
		t.Errorf("LoadSchedule() = %+v, want %+v", cfg, want)
	}
	assertNames(t, fake.input, []string{config.ParamScheduleToken, config.ParamLineChannelAccessToken, config.ParamLineUserID})
}

func TestSSMLoader_LoadAircon_ReadsOnlyAirconParameters(t *testing.T) {
	t.Parallel()

	// Arrange
	fake := &capturingGetParametersAPI{output: &ssm.GetParametersOutput{Parameters: []types.Parameter{
		param(config.ParamSwitchBotToken, testSBToken),
		param(config.ParamSwitchBotSecret, testSBSecret),
		param(config.ParamSwitchBotAirConditioner, "aircon-001"),
		param(config.ParamSwitchBotThermometer, "hub-001"),
		param(config.ParamLineChannelAccessToken, testLineToken),
		param(config.ParamLineUserID, testLineUserID),
	}}}

	// Act
	cfg, err := config.NewSSMLoader(fake).LoadAircon(context.Background())

	// Assert
	if err != nil {
		t.Fatalf("LoadAircon() error = %v", err)
	}
	want := config.Config{
		SwitchBotToken: testSBToken, SwitchBotSecret: testSBSecret,
		SwitchBotAirConditionerID: "aircon-001", SwitchBotThermometerID: "hub-001",
		LineChannelAccessToken: testLineToken, LineUserID: testLineUserID,
	}
	if cfg != want {
		t.Errorf("LoadAircon() = %+v, want %+v", cfg, want)
	}
	assertNames(t, fake.input, []string{
		config.ParamSwitchBotToken, config.ParamSwitchBotSecret, config.ParamSwitchBotAirConditioner,
		config.ParamSwitchBotThermometer, config.ParamLineChannelAccessToken, config.ParamLineUserID,
	})
}

func TestSSMLoader_LoadAircon_Errors(t *testing.T) {
	t.Parallel()

	tests := map[string]*ssm.GetParametersOutput{
		"not registered": {
			Parameters:        []types.Parameter{param(config.ParamLineChannelAccessToken, testLineToken), param(config.ParamLineUserID, testLineUserID)},
			InvalidParameters: []string{config.ParamSwitchBotAirConditioner},
		},
		"empty value": {Parameters: []types.Parameter{
			param(config.ParamSwitchBotToken, testSBToken),
			param(config.ParamSwitchBotSecret, testSBSecret),
			param(config.ParamSwitchBotAirConditioner, ""),
			param(config.ParamSwitchBotThermometer, "hub-001"),
			param(config.ParamLineChannelAccessToken, testLineToken),
			param(config.ParamLineUserID, testLineUserID),
		}},
	}

	for name, out := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			// Act
			cfg, err := config.NewSSMLoader(&capturingGetParametersAPI{output: out}).LoadAircon(context.Background())

			// Assert
			if err == nil {
				t.Fatal("LoadAircon() error = nil, want error")
			}
			if !cfg.HasLineCredentials() {
				t.Error("取得できた LINE の値が返っていません（失敗の通知に使う）")
			}
		})
	}
}

func assertNames(t *testing.T, in *ssm.GetParametersInput, want []string) {
	t.Helper()
	if in == nil {
		t.Fatal("GetParameters が呼ばれていません")
	}
	got := slices.Clone(in.Names)
	slices.Sort(got)
	want = slices.Clone(want)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("Names = %v, want %v", got, want)
	}
	if in.WithDecryption == nil || !*in.WithDecryption {
		t.Error("WithDecryption が true ではありません")
	}
}
