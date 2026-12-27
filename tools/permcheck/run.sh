#!/usr/bin/env bash
# ロールの権限の過不足と、手順書のコマンドの権限の検証（cmd/permcheck）を動かす。直接ではなく make permcheck から呼ぶ。
# 手元・pre-commit・CI で同じものが動くよう、「検証が要るか」の判定もここに置く（docs/permission-check.md）。
#
#   run.sh            master から関係するファイルが変わっていれば検証する
#   run.sh --all      変わっていなくても検証する
#   run.sh --staged   pre-commit 用。コミットに関係するファイルが含まれるときだけ検証し、コミットされない差分が残れば失敗する
#   run.sh --draft F  リポジトリに入れない手順の下書き F を調べる（ロールは直さない）
#   run.sh schemas    リソーススキーマを AWS の公開サイトから取り直す
set -euo pipefail

# 下書きの場所は、呼んだときのディレクトリから見たものなので、移動する前に絶対パスにする。
if [[ "${1:-}" == --draft ]]; then
  if [[ ! -f "${2:-}" ]]; then
    echo "permcheck: 下書きのファイルがありません: ${2:-（FILE=… で指定してください）}" >&2
    exit 2
  fi
  draft=$(cd "$(dirname "$2")" && pwd)/$(basename "$2")
fi
cd "$(dirname "$0")/../.."

# 結果に影響するファイル。手順書だけが変わったときは手順書だけを調べる（ロールの消し残しで、関係ない変更を止めないため）。
role_paths=(template.yaml infra tools/permcheck cmd/permcheck internal/permcheck go.mod go.sum)
doc_paths=(README.md docs)
paths=("${role_paths[@]}" "${doc_paths[@]}")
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
  "" | --all | --draft) ;;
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

if [[ "$mode" == --draft ]]; then
  git archive --prefix=draft/ --add-file="$draft" --prefix= "$base" template.yaml infra | permcheck draft
  exit
fi

# changed は、引数のファイルが master から変わっているかを返す（コミットしていない変更と、新しいファイルも含む）。
changed() {
  ! git diff --quiet "$base" -- "$@" || [[ -n "$(git ls-files --others --exclude-standard -- "$@")" ]]
}

if [[ "$mode" == --all ]] || changed "${role_paths[@]}"; then
  git archive "$base" template.yaml infra | permcheck
elif changed "${doc_paths[@]}"; then
  git archive "$base" template.yaml infra | permcheck runbooks
else
  echo "ロール・テンプレート・手順書は master から変わっていないので、検証しません（make permcheck-all で検証できます）。"
  exit 0
fi

untracked=$(git ls-files --others --exclude-standard -- "${paths[@]}")
if [[ "$mode" == --staged ]] && { [[ -n "$untracked" ]] || ! git diff --quiet -- "${paths[@]}"; }; then
  echo "permcheck: コミットに含まれていない変更があるので、コミットを止めました。差分を確かめて git add してからやり直してください:" >&2
  git diff --stat -- "${paths[@]}" >&2
  if [[ -n "$untracked" ]]; then echo "$untracked" >&2; fi
  exit 1
fi
