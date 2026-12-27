#!/usr/bin/env bash
# make permcheck-all が直した差分から PR を作る。開いている PR があれば中身を更新する。
# .github/workflows/permission-cleanup.yml から呼ぶ。引数は make permcheck-all の出力のファイル。
set -euo pipefail

report=$1
branch=chore/permission-cleanup
title="chore: 使わなくなったロールの権限を消す"

if git diff --quiet; then
  echo "消す権限はありません。"
  exit 0
fi

body=$(mktemp)
{
  echo "デプロイが終わって使わなくなった権限を消します（\`permission-cleanup\` ワークフローが自動で作成）。"
  echo
  echo "## 検証の結果"
  echo
  echo '```text'
  cat "$report"
  echo '```'
  echo
  echo "## マージまでの手順"
  echo
  echo "1. この PR の画面で **Approve workflows to run** を押し、CI を動かす（自動で作った PR の CI は承認待ちになる）"
  echo "1. 差分を確かめる"
  if ! git diff --quiet -- infra/iam-roles.yaml; then
    echo "1. master の \`infra/bootstrap.yaml\` をデプロイ済みか確かめる。まだなら先にデプロイする（\`docs/deploy-setup.md\` 2 節。先に権限を消すと、リソースを消せずに失敗する）"
    echo "1. この PR の \`infra/iam-roles.yaml\` を、ルートユーザーでデプロイする（同 0.1 節）"
  fi
  if ! git diff --quiet -- infra/bootstrap.yaml; then
    echo "1. この PR の \`infra/bootstrap.yaml\` を、作業用ロールでデプロイする（同 2 節）"
  fi
  echo "1. マージする"
  echo
  echo "このブランチはワークフローが上書きします。手で直すときは別のブランチで行ってください。"
} >"$body"

git switch --quiet -c "$branch"
git -c user.name="github-actions[bot]" -c user.email="41898282+github-actions[bot]@users.noreply.github.com" \
  commit --quiet --all --message "$title"
git push --quiet --force "https://x-access-token:${GH_TOKEN}@github.com/${GITHUB_REPOSITORY}.git" "HEAD:refs/heads/${branch}"

pulls="repos/${GITHUB_REPOSITORY}/pulls"
number=$(gh api "${pulls}?state=open&head=${GITHUB_REPOSITORY_OWNER}:${branch}" --jq '.[0].number // empty')
if [[ -n "$number" ]]; then
  gh api -X PATCH "${pulls}/${number}" -F "body=@${body}" --jq .html_url
else
  gh api -X POST "$pulls" -f title="$title" -f head="$branch" -f base=master -F "body=@${body}" --jq .html_url
fi
