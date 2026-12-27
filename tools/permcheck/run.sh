#!/usr/bin/env bash
# ロールの権限の過不足の検証（cmd/permcheck）を動かす。直接ではなく make permcheck から呼ぶ。
# 手元・pre-commit・CI で同じものが動くよう、「検証が要るか」の判定もここに置く（docs/permission-check.md）。
#
#   run.sh            master から関係するファイルが変わっていれば検証する
#   run.sh --all      変わっていなくても検証する
#   run.sh --staged   pre-commit 用。コミットに関係するファイルが含まれるときだけ検証し、コミットされない差分が残れば失敗する
#   run.sh schemas    リソーススキーマを AWS の公開サイトから取り直す
set -euo pipefail
cd "$(dirname "$0")/../.."

# 結果に影響するファイル。
paths=(template.yaml infra tools/permcheck cmd/permcheck internal/permcheck go.mod go.sum)
base_ref=origin/master

# go があれば直接、無ければ開発用コンテナで動かす（Go のバージョンはどちらも go.mod と同じ）。
permcheck() {
  if command -v go >/dev/null 2>&1; then
    go run ./cmd/permcheck "$@"
  else
    docker compose --progress quiet run --rm --build -T dev go run ./cmd/permcheck "$@"
  fi
}

mode=${1:-}
case "$mode" in
  schemas)
    permcheck schemas </dev/null
    exit
    ;;
  --staged)
    if git diff --cached --quiet -- "${paths[@]}"; then
      exit 0
    fi
    ;;
  "" | --all) ;;
  *)
    echo "permcheck: 使い方が違います: $mode" >&2
    exit 2
    ;;
esac

# 消すリソースの権限を残すため、master との分岐点のテンプレートと比べる。
if ! base=$(git merge-base HEAD "$base_ref"); then
  echo "permcheck: ${base_ref} との分岐点が分かりません。git fetch origin master（浅いクローンなら git fetch --unshallow）を実行してください" >&2
  exit 2
fi

if [[ -z "$mode" ]] && git diff --quiet "$base" -- "${paths[@]}" &&
  [[ -z "$(git ls-files --others --exclude-standard -- "${paths[@]}")" ]]; then
  echo "ロールとテンプレートは master から変わっていないので、検証しません（make permcheck-all で検証できます）。"
  exit 0
fi

git archive "$base" template.yaml infra | permcheck

untracked=$(git ls-files --others --exclude-standard -- "${paths[@]}")
if [[ "$mode" == --staged ]] && { [[ -n "$untracked" ]] || ! git diff --quiet -- "${paths[@]}"; }; then
  echo "permcheck: コミットに含まれていない変更があるので、コミットを止めました。差分を確かめて git add してからやり直してください:" >&2
  git diff --stat -- "${paths[@]}" >&2
  if [[ -n "$untracked" ]]; then echo "$untracked" >&2; fi
  exit 1
fi
