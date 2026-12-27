# syntax=docker/dockerfile:1

# cfn-lint 専用のコンテナ。手元も CI も make cfn-lint だけを呼び、同じイメージで template.yaml と infra/*.yaml を検査する。
# 開発用コンテナ（リポジトリ直下の Dockerfile）のベースは pull に Docker Hub のログインが要り、CI でビルドできないので分けている。

# ログインの要らない Python の公式イメージ。タグは読みやすさのため、実体は digest で固定する。
FROM python:3.14-slim@sha256:6d1ef73b35eb9aa9e2e268517bc82e2e8ec7a74dbac397b46c70b020331084d0

# 依存もすべてバージョンとハッシュで固定する。更新の PR は Dependabot が作る（.github/dependabot.yml）。
COPY requirements.txt /tmp/requirements.txt
RUN pip install --no-cache-dir --disable-pip-version-check --root-user-action=ignore \
        --require-hashes --only-binary :all: -r /tmp/requirements.txt \
    && rm /tmp/requirements.txt

WORKDIR /workspace
USER nobody
ENTRYPOINT ["cfn-lint"]
