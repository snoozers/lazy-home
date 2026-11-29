# syntax=docker/dockerfile:1

# 開発用コンテナ。入れるのは Go と golangci-lint だけ（SAM CLI は入れない）。
# Mac に Go を直接入れず、make test / make lint からこのコンテナを呼ぶ。

# ベースは Docker Hardened Images の Go（-dev 系）。タグは読みやすさのため、実体は digest で固定する。
# Go のバージョンを上げるときは go.mod の go ディレクティブも合わせる（CI は go.mod から Go を入れる）。
FROM dhi.io/golang:1.27.4-debian13-dev@sha256:776023be6bf046b08228674d7b8253acbc08e29caa67d77c844863fe40908e06

# バージョンを上げるときは .github/workflows/ci.yml の golangci-lint のバージョンも合わせる。
ARG GOLANGCI_LINT_VERSION=v2.15.0

# Go のモジュールのチェックサム DB で検証されたソースから、このイメージの Go でビルドする。
RUN GOBIN=/usr/local/bin go install "github.com/golangci/golangci-lint/v2/cmd/golangci-lint@${GOLANGCI_LINT_VERSION}" \
    && golangci-lint version \
    && rm -rf /root/.cache/go-build /go/pkg/mod

# ホストからバインドマウントしたリポジトリを git が「所有者が違う」と拒否しないようにする。
RUN git config --global --add safe.directory /workspace

WORKDIR /workspace
