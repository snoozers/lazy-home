package config_test

import (
	"context"
	"errors"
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
