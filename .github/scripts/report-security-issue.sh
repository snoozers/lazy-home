#!/usr/bin/env bash
# セキュリティチェックで見つかった問題を、`security` ラベル付きの Issue で知らせる。
# 同じタイトルの Issue が開いていれば、新しく立てずにコメントを足す（毎週同じ Issue が増えないように）。
#
# 使い方: report-security-issue.sh <タイトル> <本文のファイル>
# 必要な環境変数: GH_TOKEN（issues: write）、GH_REPO（owner/name）
# .github/workflows/security.yml の report ジョブから呼ぶ。仕組みの全体は docs/security-checks.md。
set -euo pipefail

readonly LABEL="security"
readonly LABEL_COLOR="b60205"
readonly LABEL_DESCRIPTION="定期セキュリティチェックで見つかった問題（docs/security-checks.md）"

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
  gh issue create --title "$title" --label "$LABEL" --body-file "$body_file"
fi
