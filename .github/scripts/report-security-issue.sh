#!/usr/bin/env bash
# セキュリティチェックで見つかった問題を、`security` ラベル付きの Issue で知らせる。
# 起票先はタスク管理用の非公開リポジトリ（snoozers/external-brain）。lazy-home は public で Issues を無効にしている。
# 同じタイトルの Issue が開いていれば、新しく立てずにコメントを足す（毎週同じ Issue が増えないように）。
# 新しく立てるときは external-brain の運用に合わせて project:lazy-home と status:inbox も付ける（週次の triage に載せる）。
#
# 使い方: report-security-issue.sh <タイトル> <本文のファイル>
# 必要な環境変数: GH_TOKEN（起票先の Issues: write）、GH_REPO（起票先の owner/name）
# .github/workflows/security.yml の report ジョブから呼ぶ。仕組みの全体は docs/security-checks.md。
set -euo pipefail

readonly LABEL="security"
readonly LABEL_COLOR="b60205"
readonly LABEL_DESCRIPTION="lazy-home の定期セキュリティチェックで見つかった問題（lazy-home の docs/security-checks.md）"
# 起票先にすでにあるラベル。新しく立てる Issue にだけ付ける。
readonly EXTRA_LABELS=("project:lazy-home" "status:inbox")

die() {
  echo "report-security-issue: $*" >&2
  exit 1
}

[[ $# -eq 2 ]] || die "使い方: $0 <タイトル> <本文のファイル>"
title=$1
body_file=$2
[[ -n "$title" ]] || die "タイトルが空です"
[[ -s "$body_file" ]] || die "本文のファイルがないか空です: $body_file"
[[ -n "${GH_TOKEN:-}" ]] || die "GH_TOKEN がありません"
[[ -n "${GH_REPO:-}" ]] || die "GH_REPO がありません"

# ラベルがなければ作る。あるときは色や説明を書き換えない。
if ! gh api "repos/${GH_REPO}/labels/${LABEL}" --silent 2>/dev/null; then
  gh label create "$LABEL" --color "$LABEL_COLOR" --description "$LABEL_DESCRIPTION"
fi

# 検索は部分一致なので、タイトルの完全一致は jq で確かめる。
existing=$(
  gh issue list --label "$LABEL" --state open --limit 100 --json number,title |
    jq -r --arg title "$title" '[.[] | select(.title == $title)][0].number // empty'
)

if [[ -n "$existing" ]]; then
  gh issue comment "$existing" --body-file "$body_file"
  echo "既存の Issue #${existing} にコメントしました"
else
  label_args=(--label "$LABEL")
  for extra in "${EXTRA_LABELS[@]}"; do
    label_args+=(--label "$extra")
  done
  gh issue create --title "$title" "${label_args[@]}" --body-file "$body_file"
fi
