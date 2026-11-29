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

## 役割分担: ECC と claude-code-harness

| 領域 | 担当 | 正本 |
|---|---|---|
| アプリケーションの品質（コーディング規約、テスト、セキュリティ、設計パターン、コードレビュー観点） | ECC | `.claude/rules/`（`common/` と各言語のディレクトリ） |
| 開発フロー（計画、実装、レビュー、リリース、Plans.md による進捗管理） | claude-code-harness | harness の skills（`harness-plan` / `harness-work` / `harness-review` / `harness-release` / `harness-sync`）と `Plans.md` |
| ガードレール（危険コマンドの抑止、秘密情報の保護、権限） | claude-code-harness | harness の hooks、`harness.toml`、`.claude/settings.json` |

### 判断基準
- 「何が良いコードか」は ECC の規約に従う。
- 「どの手順で進めるか」「何をしてはいけないか」は claude-code-harness に従う。
- ECC の規約には開発フローやツール運用に関する記述もある（`common/development-workflow.md`、`common/git-workflow.md`、`common/agents.md`、`common/hooks.md`、`common/performance.md` など）。これらが harness と食い違う場合は harness を優先し、ECC の記述は品質面の参考として扱う。
  - 例: 計画・TDD・レビューの進め方は harness-plan / harness-work / harness-review の手順を使う。
  - 例: ECC のエージェント（`ecc:*`）はこのプロジェクトには導入していない。サブエージェントは harness のもの（`harness:worker` / `harness:reviewer` など）を使う。
  - 例: コミットメッセージは Conventional Commits（`feat:` / `fix:` / `chore:` …）。説明部分は日本語で書く。
- ガードレール（hooks の警告・ブロック、`permissions` の deny / ask）は、ECC の規約を理由に回避しない。
