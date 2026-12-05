package config

import (
	"context"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ssm"
)

// lineParamNames は LoadLine が SSM から読み込むパラメータ名の一覧。
var lineParamNames = []string{
	ParamLineChannelAccessToken,
	ParamLineUserID,
}

// LoadLine は LINE 通知に必要な 2 つのパラメータだけを読み込む。
// 合言葉や SwitchBot の秘密を読む権限を持たない関数（停止用 Lambda）が使う。
// 返す Config には LINE の値だけが入る。失敗しても、取得できた範囲の値は詰めて返す。
func (l *SSMLoader) LoadLine(ctx context.Context) (Config, error) {
	out, err := l.client.GetParameters(ctx, &ssm.GetParametersInput{
		Names:          lineParamNames,
		WithDecryption: aws.Bool(true),
	})
	if err != nil {
		return Config{}, fmt.Errorf("config: SSM からの取得に失敗しました: %w", err)
	}

	full := buildConfig(out)
	cfg := Config{
		LineChannelAccessToken: full.LineChannelAccessToken,
		LineUserID:             full.LineUserID,
	}

	if len(out.InvalidParameters) > 0 {
		return cfg, fmt.Errorf("config: 取得できないパラメータが %d 件あります", len(out.InvalidParameters))
	}

	if !cfg.HasLineCredentials() {
		return cfg, fmt.Errorf("config: LINE のパラメータの値が空です")
	}

	return cfg, nil
}
