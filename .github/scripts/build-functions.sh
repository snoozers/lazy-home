#!/usr/bin/env bash
# Lambda の関数（cmd/wake、cmd/guard）を build/<名前>/bootstrap にビルドする。
# template.yaml の Code がこのフォルダを指し、aws cloudformation package が zip にして S3 に置く。
# ci.yml と deploy.yml の両方から呼び、CI で確かめたのと同じビルドをデプロイする。
set -euo pipefail

cd "$(dirname "$0")/../.."

# provided.al2023 は zip の直下の bootstrap を実行する。template.yaml の Architectures（arm64）と合わせる。
export GOOS=linux GOARCH=arm64 CGO_ENABLED=0
for fn in wake guard; do
  go build -trimpath -o "build/${fn}/bootstrap" "./cmd/${fn}"
done
