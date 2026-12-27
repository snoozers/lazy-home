# Go のコマンドはすべて開発用コンテナ（compose.yaml の dev）の中で動かす。Mac に Go は要らない。
COMPOSE ?= docker compose
# --build: Dockerfile を変えたら次の実行で作り直す（変わっていなければキャッシュで済む）。
DEV := $(COMPOSE) run --rm --build dev
# make audit で引き受ける監査用ロールのプロファイル（docs/security-checks.md）。
AUDIT_PROFILE ?= lazy-home-audit

.PHONY: test lint cfn-lint permcheck permcheck-all permcheck-runbook permcheck-schemas fmt shell audit

## test: 全パッケージのテスト（レースディテクタとカバレッジ付き）
test:
	$(DEV) go test -race -cover ./...

## lint: go vet と golangci-lint（gofmt / goimports の整形チェックを含む）
lint:
	$(DEV) sh -c 'go vet ./... && golangci-lint run ./...'

## cfn-lint: CloudFormation のテンプレートの検査（CI も同じコマンドを呼ぶ）
# W3002（aws cloudformation package が要るローカルのパス）は、template.yaml の Code で意図して使っているので無視する。
cfn-lint:
	$(COMPOSE) run --rm --build cfn-lint --regions ap-northeast-1 --ignore-checks W3002 -- template.yaml infra/*.yaml

## permcheck: デプロイに使うロールの権限の過不足を調べて直し、手順書のコマンドの権限も調べる（pre-commit と CI も同じコマンドを呼ぶ。docs/permission-check.md）
# go があれば直接、無ければ開発用コンテナで動く。master から関係するファイルが変わっていなければ何もしない。
permcheck:
	@tools/permcheck/run.sh $(PERMCHECK_ARGS)

## permcheck-all: 変わっていなくても過不足を調べて直す
permcheck-all:
	@tools/permcheck/run.sh --all

## permcheck-runbook: 手順の下書きのコマンドが、実行するロールの権限で足りるかを調べる（FILE=下書きの Markdown）
permcheck-runbook:
	@tools/permcheck/run.sh --draft "$(FILE)"

## permcheck-schemas: 使っている種類のリソーススキーマを AWS の公開サイトから取り直す
permcheck-schemas:
	@tools/permcheck/run.sh schemas

## fmt: gofmt / goimports で整形する
fmt:
	$(DEV) golangci-lint fmt ./...

## shell: 開発用コンテナのシェルに入る
shell:
	$(DEV) bash

## audit: AWS の設定チェックを詳細付きで実行する（先に aws login。監査用ロールで読み取りだけを行う）
# 一時認証情報は環境変数でコンテナに渡す（コマンドラインに値を出さない）。
audit:
	@eval "$$(aws configure export-credentials --profile $(AUDIT_PROFILE) --format env)" && \
		$(COMPOSE) run --rm --build \
		-e AWS_ACCESS_KEY_ID -e AWS_SECRET_ACCESS_KEY -e AWS_SESSION_TOKEN -e AWS_REGION=ap-northeast-1 \
		dev go run ./cmd/audit -detail
