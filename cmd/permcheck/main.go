// Command permcheck は、デプロイに使う IAM ロールの権限の過不足を調べ、直せるものはテンプレートを直す。
// 手順書の aws コマンドが、実行するロールの権限で足りるかも調べる。
// AWS には接続しない。手元・pre-commit・CI のどれからも make permcheck で動かす。仕組みの全体は docs/permission-check.md。
//
//	permcheck < master 側のテンプレートの tar   過不足を調べて直す
//	permcheck runbooks < 同じ tar              手順書だけを調べる（ロールは直さない）
//	permcheck draft < 同じ tar と draft/ の下書き   リポジトリに入れない手順の下書きを調べる
//	permcheck schemas                           リソーススキーマを AWS の公開サイトから取り直す
//
// 人が直す指摘が残れば終了コード 1、検証できなければ 2 を返す。自動で直しただけなら 0 で、CI は git diff で気づく。
package main

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/snoozers/lazy-home/internal/permcheck"
)

const fetchTimeout = 2 * time.Minute

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	var code int
	var err error
	switch {
	case len(args) == 0:
		code, err = check(".", os.Stdin, os.Stdout)
	case len(args) == 1 && args[0] == "runbooks":
		code, err = checkRunbooks(".", os.Stdin, os.Stdout)
	case len(args) == 1 && args[0] == "draft":
		code, err = checkDraft(".", os.Stdin, os.Stdout)
	case len(args) == 1 && args[0] == "schemas":
		ctx, cancel := context.WithTimeout(context.Background(), fetchTimeout)
		defer cancel()
		err = updateSchemas(ctx, ".", permcheck.SchemaURL, os.Stdout)
	default:
		err = fmt.Errorf("使い方が違います: %v", args)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "permcheck:", err)
		return exitError
	}
	return code
}
