# Go のコマンドはすべて開発用コンテナ（compose.yaml の dev）の中で動かす。Mac に Go は要らない。
COMPOSE ?= docker compose
# --build: Dockerfile を変えたら次の実行で作り直す（変わっていなければキャッシュで済む）。
DEV := $(COMPOSE) run --rm --build dev

.PHONY: test lint fmt shell

## test: 全パッケージのテスト（レースディテクタとカバレッジ付き）
test:
	$(DEV) go test -race -cover ./...

## lint: go vet と golangci-lint（gofmt / goimports の整形チェックを含む）
lint:
	$(DEV) sh -c 'go vet ./... && golangci-lint run ./...'

## fmt: gofmt / goimports で整形する
fmt:
	$(DEV) golangci-lint fmt ./...

## shell: 開発用コンテナのシェルに入る
shell:
	$(DEV) bash
