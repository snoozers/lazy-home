package main

import (
	"context"
	"fmt"
	"strings"
)

// Finding は監査で見つかった問題 1 件。Check はチェックの名前、Detail は人が読む説明。
type Finding struct {
	Check  string
	Detail string
}

// Check は監査のチェック 1 つ。Run は見つかった問題を返す。
// 最後まで調べられなかったときは error を返す（それまでに見つかった問題も返してよい）。
type Check struct {
	Name string
	Run  func(ctx context.Context) ([]Finding, error)
}

// runChecks はすべてのチェックを順に実行し、見つかった問題をまとめて返す。
// 実行できなかったチェックも問題として扱う（権限の不足などで黙って素通りしないように）。
func runChecks(ctx context.Context, checks []Check) []Finding {
	var all []Finding
	for _, c := range checks {
		found, err := c.Run(ctx)
		all = append(all, found...)
		if err != nil {
			all = append(all, Finding{Check: c.Name, Detail: "チェックを最後まで実行できませんでした: " + err.Error()})
		}
	}
	return all
}

// renderDetail は問題の一覧を Markdown の表にする。手元で確かめるとき（-detail）だけ使う。
func renderDetail(findings []Finding) string {
	if len(findings) == 0 {
		return "AWS の設定チェック: 問題は見つかりませんでした。\n"
	}

	var b strings.Builder
	fmt.Fprintf(&b, "AWS の設定チェック: 問題が %d 件見つかりました。\n\n", len(findings))
	b.WriteString("| チェック | 内容 |\n|---|---|\n")
	for _, f := range findings {
		fmt.Fprintf(&b, "| %s | %s |\n", escapeCell(f.Check), escapeCell(f.Detail))
	}
	return b.String()
}

// renderSummary は件数だけを書く。リポジトリが public で、Issue と Actions のログは誰でも読めるため、
// どのチェックで何が見つかったかは書かない（攻撃の手がかりを公開しない）。
func renderSummary(findings []Finding) string {
	if len(findings) == 0 {
		return "AWS の設定チェック: 問題は見つかりませんでした。\n"
	}
	return fmt.Sprintf("AWS の設定チェック: 問題が %d 件見つかりました。\n"+
		"このリポジトリは公開されているため、詳細はここには書きません。"+
		"手元で `make audit` を実行して確認してください（docs/security-checks.md の「AWS の設定チェック」）。\n",
		len(findings))
}

func escapeCell(s string) string {
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	return strings.ReplaceAll(s, "|", "\\|")
}
