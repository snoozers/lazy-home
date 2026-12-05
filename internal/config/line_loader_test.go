package config_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/ssm"
	"github.com/aws/aws-sdk-go-v2/service/ssm/types"

	"github.com/snoozers/lazy-home/internal/config"
)

// capturingGetParametersAPI は渡された入力を記録する。
type capturingGetParametersAPI struct {
	output *ssm.GetParametersOutput
	err    error
	input  *ssm.GetParametersInput
}

func (f *capturingGetParametersAPI) GetParameters(_ context.Context, in *ssm.GetParametersInput, _ ...func(*ssm.Options)) (*ssm.GetParametersOutput, error) {
	f.input = in
	return f.output, f.err
}

func TestSSMLoader_LoadLine_RequestsOnlyLineParameters(t *testing.T) {
	t.Parallel()

	// Arrange
	fake := &capturingGetParametersAPI{output: &ssm.GetParametersOutput{}}
	loader := config.NewSSMLoader(fake)

	// Act
	_, _ = loader.LoadLine(context.Background())

	// Assert
	if fake.input == nil {
		t.Fatal("GetParameters が呼ばれていません")
	}
	want := []string{config.ParamLineChannelAccessToken, config.ParamLineUserID}
	got := slices.Clone(fake.input.Names)
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("Names = %v, want %v", got, want)
	}
	if fake.input.WithDecryption == nil || !*fake.input.WithDecryption {
		t.Error("WithDecryption が true ではありません")
	}
}

func TestSSMLoader_LoadLine(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		output    *ssm.GetParametersOutput
		err       error
		wantErr   bool
		wantToken string
		wantUser  string
	}{
		{
			name: "両方そろっている",
			output: &ssm.GetParametersOutput{Parameters: []types.Parameter{
				param(config.ParamLineChannelAccessToken, testLineToken),
				param(config.ParamLineUserID, testLineUserID),
			}},
			wantToken: testLineToken,
			wantUser:  testLineUserID,
		},
		{
			name:    "SSM の呼び出しに失敗",
			err:     errors.New("boom"),
			wantErr: true,
		},
		{
			name: "取得できないパラメータがある",
			output: &ssm.GetParametersOutput{
				Parameters:        []types.Parameter{param(config.ParamLineChannelAccessToken, testLineToken)},
				InvalidParameters: []string{config.ParamLineUserID},
			},
			wantErr:   true,
			wantToken: testLineToken,
		},
		{
			name: "値が空",
			output: &ssm.GetParametersOutput{Parameters: []types.Parameter{
				param(config.ParamLineChannelAccessToken, ""),
				param(config.ParamLineUserID, testLineUserID),
			}},
			wantErr:  true,
			wantUser: testLineUserID,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			// Arrange
			loader := config.NewSSMLoader(&capturingGetParametersAPI{output: tt.output, err: tt.err})

			// Act
			cfg, err := loader.LoadLine(context.Background())

			// Assert
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if cfg.LineChannelAccessToken != tt.wantToken || cfg.LineUserID != tt.wantUser {
				t.Errorf("cfg = %+v, want token=%q user=%q", cfg, tt.wantToken, tt.wantUser)
			}
			if cfg.WakeToken != "" || cfg.SwitchBotToken != "" || cfg.SwitchBotSecret != "" {
				t.Error("LINE 以外の値が入っています")
			}
		})
	}
}
