package config_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ssm"
	"github.com/aws/aws-sdk-go-v2/service/ssm/types"

	"github.com/snoozers/lazy-home/internal/config"
)

// テスト専用のダミー値。本物の token / secret ではない。
const (
	testWakeToken  = "dummy-wake-token"
	testSBToken    = "dummy-switchbot-token"  //nolint:gosec // テスト専用のダミー値
	testSBSecret   = "dummy-switchbot-secret" //nolint:gosec // テスト専用のダミー値
	testSceneID    = "scene-001"
	testLineToken  = "dummy-line-token"
	testLineUserID = "dummy-line-user-id"
)

type fakeGetParametersAPI struct {
	output *ssm.GetParametersOutput
	err    error
	calls  int
}

func (f *fakeGetParametersAPI) GetParameters(_ context.Context, _ *ssm.GetParametersInput, _ ...func(*ssm.Options)) (*ssm.GetParametersOutput, error) {
	f.calls++
	return f.output, f.err
}

func param(name, value string) types.Parameter {
	return types.Parameter{Name: aws.String(name), Value: aws.String(value)}
}

func fullOutput() *ssm.GetParametersOutput {
	return &ssm.GetParametersOutput{
		Parameters: []types.Parameter{
			param(config.ParamWakeToken, testWakeToken),
			param(config.ParamSwitchBotToken, testSBToken),
			param(config.ParamSwitchBotSecret, testSBSecret),
			param(config.ParamSwitchBotCurtainScene, testSceneID),
			param(config.ParamLineChannelAccessToken, testLineToken),
			param(config.ParamLineUserID, testLineUserID),
		},
	}
}

func TestSSMLoader_Load_AllParametersFound(t *testing.T) {
	t.Parallel()

	// Arrange
	fake := &fakeGetParametersAPI{output: fullOutput()}
	loader := config.NewSSMLoader(fake)

	// Act
	cfg, err := loader.Load(context.Background())

	// Assert
	if err != nil {
		t.Fatalf("Load() error = %v, want nil", err)
	}
	want := config.Config{
		WakeToken:               testWakeToken,
		SwitchBotToken:          testSBToken,
		SwitchBotSecret:         testSBSecret,
		SwitchBotCurtainSceneID: testSceneID,
		LineChannelAccessToken:  testLineToken,
		LineUserID:              testLineUserID,
	}
	if cfg != want {
		t.Fatalf("Load() cfg = %+v, want %+v", cfg, want)
	}
}

func TestSSMLoader_Load_InvalidParameters(t *testing.T) {
	t.Parallel()

	// Arrange
	out := fullOutput()
	out.InvalidParameters = []string{config.ParamLineUserID}
	fake := &fakeGetParametersAPI{output: out}
	loader := config.NewSSMLoader(fake)

	// Act
	cfg, err := loader.Load(context.Background())

	// Assert
	if err == nil {
		t.Fatal("Load() error = nil, want error")
	}
	if cfg.WakeToken != testWakeToken {
		t.Errorf("Load() cfg.WakeToken = %q, want %q（取得できた分は返す）", cfg.WakeToken, testWakeToken)
	}
}

func TestSSMLoader_Load_APIError(t *testing.T) {
	t.Parallel()

	// Arrange
	wantErr := errors.New("boom")
	fake := &fakeGetParametersAPI{err: wantErr, output: &ssm.GetParametersOutput{}}
	loader := config.NewSSMLoader(fake)

	// Act
	cfg, err := loader.Load(context.Background())

	// Assert
	if err == nil {
		t.Fatal("Load() error = nil, want error")
	}
	if cfg != (config.Config{}) {
		t.Errorf("Load() cfg = %+v, want zero value", cfg)
	}
}

func TestSSMLoader_Load_EmptyValue(t *testing.T) {
	t.Parallel()

	// Arrange
	out := fullOutput()
	out.Parameters[0] = param(config.ParamWakeToken, "")
	fake := &fakeGetParametersAPI{output: out}
	loader := config.NewSSMLoader(fake)

	// Act
	_, err := loader.Load(context.Background())

	// Assert
	if err == nil {
		t.Fatal("Load() error = nil, want error（空値は失敗扱い）")
	}
}

func TestSSMLoader_Load_OptionalAirConditionerParametersMissingIsNotAnError(t *testing.T) {
	t.Parallel()

	// Arrange
	out := fullOutput()
	out.InvalidParameters = []string{config.ParamSwitchBotAirConditioner, config.ParamSwitchBotThermometer}
	loader := config.NewSSMLoader(&fakeGetParametersAPI{output: out})

	// Act
	cfg, err := loader.Load(context.Background())

	// Assert
	if err != nil {
		t.Fatalf("Load() error = %v, want nil", err)
	}
	if cfg.HasAirConditioner() {
		t.Error("HasAirConditioner() = true, want false")
	}
}

func TestSSMLoader_Load_RequestsOptionalAirConditionerParameters(t *testing.T) {
	t.Parallel()

	// Arrange
	out := fullOutput()
	out.Parameters = append(out.Parameters,
		param(config.ParamSwitchBotAirConditioner, "aircon-001"),
		param(config.ParamSwitchBotThermometer, "hub-001"),
	)
	fake := &recordingGetParametersAPI{output: out}
	loader := config.NewSSMLoader(fake)

	// Act
	cfg, err := loader.Load(context.Background())

	// Assert
	if err != nil {
		t.Fatalf("Load() error = %v, want nil", err)
	}
	if cfg.SwitchBotAirConditionerID != "aircon-001" || cfg.SwitchBotThermometerID != "hub-001" {
		t.Errorf("Load() aircon/thermometer = %q/%q, want aircon-001/hub-001", cfg.SwitchBotAirConditionerID, cfg.SwitchBotThermometerID)
	}
	if !cfg.HasAirConditioner() {
		t.Error("HasAirConditioner() = false, want true")
	}
	for _, name := range []string{config.ParamSwitchBotAirConditioner, config.ParamSwitchBotThermometer} {
		if !slices.Contains(fake.names, name) {
			t.Errorf("requested names %v do not include %s", fake.names, name)
		}
	}
	if len(fake.names) > maxGetParametersNames {
		t.Errorf("requested %d names, GetParameters accepts at most %d", len(fake.names), maxGetParametersNames)
	}
}

// maxGetParametersNames は SSM の GetParameters に一度に渡せる名前の上限。
const maxGetParametersNames = 10

type recordingGetParametersAPI struct {
	output *ssm.GetParametersOutput
	names  []string
}

func (f *recordingGetParametersAPI) GetParameters(_ context.Context, in *ssm.GetParametersInput, _ ...func(*ssm.Options)) (*ssm.GetParametersOutput, error) {
	f.names = in.Names
	return f.output, nil
}

func TestConfig_HasAirConditioner(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		cfg  config.Config
		want bool
	}{
		"both":           {config.Config{SwitchBotAirConditionerID: "a", SwitchBotThermometerID: "t"}, true},
		"no thermometer": {config.Config{SwitchBotAirConditionerID: "a"}, false},
		"no aircon":      {config.Config{SwitchBotThermometerID: "t"}, false},
		"neither":        {config.Config{}, false},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if got := tc.cfg.HasAirConditioner(); got != tc.want {
				t.Errorf("HasAirConditioner() = %v, want %v", got, tc.want)
			}
		})
	}
}
