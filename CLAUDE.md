# lazy-home

スマートホーム自動化（LINE / SwitchBot / Sesame / IFTTT / Twitter / AWS IoT Events）を AWS SAM（Python 3.9）で動かすプロジェクト。

## 応答言語
- ユーザーへの回答は日本語で行う。

## 構成
- `template.yaml` — SAM テンプレート（Lambda / API Gateway / Step Functions / IoT Events DetectorModel）
- `src/dispatcher/<service>/app.py` — 外部サービスの Webhook 受信 Lambda
- `src/routine/<routine>/<function>/app.py` — 定型処理（auto_lock、morning など）
- `layer/` — 共通レイヤー（`aws.py` / `linebot.py` / `sesame.py` / `switchbot.py`）
- `statemachine/` — Step Functions 定義
- `script/` — 補助スクリプト（Docker で実行。`make init` / `make set-switch-bot-webhook`）
- `tests/unit`, `tests/integration` — pytest

## 開発コマンド
- ビルド: `sam build --use-container`
- テスト: `pip install -r tests/requirements.txt && pytest -s -k test_lambda_handler`
- ローカル実行用パラメータ: `env.json`（`env.json.example` をコピー。git 管理外）

## デプロイ
- `master` に push すると、`layer/` `src/` `statemachine/` `template.yaml` の変更で GitHub Actions（`.github/workflows/deployer.yml`）が `sam deploy` を実行する。
- 手動の `sam deploy` やリソース削除は必ず確認を取ってから実行する。

## 安全ルール
- `env.json` などの秘密情報は読み込まず、コミットもしない。
- 新しいシークレットを追加するときは `template.yaml` の Parameters、`env.json.example`、`deployer.yml` の `--parameter-overrides` をそろえて更新する。

## タスク管理
- タスクは `Plans.md` で管理する（harness-plan / harness-work / harness-sync）。
