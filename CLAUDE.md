# lazy-home

スマートホーム自動化（SwitchBot / Sesame / LINE など）のプロジェクト。

## 現状
- Go（AWS Lambda、CloudFormation）で稼働中。
- 稼働中: 起床 API（`cmd/wake`）、攻撃の検知と自動停止（`cmd/guard`）、週 1 回の AWS 監査（`cmd/audit`）。
- 未着手: 玄関の施錠・解錠（UC-D*）と外出・帰宅（UC-O*）。
- 要件と仕様の正本は `docs/requirements.md`。仕様を変えるときはコードと一緒に直す。冒頭の「実装状況」の表も更新する。

## 構成
- `cmd/<name>`: コマンドごとの main。ロジックは `handler.go` に置き、`main.go` は配線だけにする。
- `internal/`: 設定の読み込み（SSM）、SwitchBot・LINE のクライアント。
- `template.yaml`: アプリのリソース。`infra/*.yaml`: デプロイ用・作業用の IAM ロールと、Lambda の zip の置き場の S3 バケット（手動デプロイ）。
- 新しい種類の AWS リソースを足すときは、`infra/` のロールにその作成・タグ付けの権限と、`cmd/audit` の確認も合わせて見直す（`docs/requirements.md` 6.4.3、`docs/security-checks.md`）。ロールの過不足は `make permcheck` で調べて直す（`docs/permission-check.md`）。

## 開発コマンド
- Go は手元に入れず、開発用コンテナで動かす: `make test` / `make lint` / `make fmt` / `make shell`。
- `template.yaml` と `infra/*.yaml` を変えたら `make cfn-lint`（専用のコンテナ `tools/cfn-lint`。docker の無いクラウドのセッションでは走らせず、CI で確かめる）。
- `template.yaml` と `infra/*.yaml` を変えたら `make permcheck`（docker の無いクラウドのセッションでも `go` で動く）。pre-commit と CI も同じコマンドを動かす。`git commit --no-verify` で飛ばさない。
- 手順書（`docs/deploy-setup.md` など）を変えたときも `make permcheck` を動かす。ユーザーに AWS の手作業（`aws` コマンド、コンソールの操作）を頼む・案内するときは、チャットだけの短いものでも、先に `runbook` skill を使い、`make permcheck-runbook FILE=下書き` で実行するロールの権限を確かめてから出す（`docs/permission-check.md` 8 節）。

## 応答言語
- ユーザーへの回答は日本語で行う。

## デプロイ
- `template.yaml` と Go のコードは、master への push で GitHub Actions（`deploy.yml`、OIDC）が自動でデプロイする。master へのマージは本番への反映になる。
- `infra/*.yaml` のデプロイ、SSM の値の変更、自動停止からの復旧は手動（`docs/deploy-setup.md`）。
- 手動のデプロイや AWS リソースの削除は必ず確認を取ってから実行する。

## 安全ルール
- 秘密（合言葉、SwitchBot・LINE のトークンなど）は SSM Parameter Store（`/lazy-home/*`）にだけ置く。コード・テンプレート・CI のシークレットには書かない。
- `env.json`、`.env`、`samconfig.toml` などの秘密情報は読み込まず、コミットもしない。
- public リポジトリなので、AWS アカウントの設定の詳細（ARN、監査の結果など）を Issue・ログ・コミットに出さない。

## タスク管理
- タスクは `Plans.md` で管理する（harness-plan / harness-work / harness-sync）。`Plans.md` はローカルだけのファイルで、git 管理していない（`.gitignore`）。クローンしたばかりの環境には無い。
- Issue は snoozers/external-brain に起票する（lazy-home のリポジトリは Issues を無効にしている）。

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
