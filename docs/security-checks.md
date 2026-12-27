# 定期セキュリティチェック

セキュリティチェックを定期的に自動で行い、問題があれば開発者に知らせる仕組み（external-brain の Issue #4）。
自動で直せるもの（依存ライブラリ）は Dependabot が修正の PR を作り、開発者は PR をマージするだけで反映できる。
自動で直せないものは通知までにして、この文書の手順で人が直す。

## 1. 領域ごとのフロー

| 領域 | 検知 | 通知 | 修正案 | 承認 | 反映 |
|---|---|---|---|---|---|
| A. 依存ライブラリと Go 本体の脆弱性 | Dependabot alerts（脆弱性の公開時）と、govulncheck（`security.yml`。PR・master への push・週 1 回） | Dependabot alerts のメール。週 1 回の govulncheck で見つかったら GitHub の通知メール（2 節） | Dependabot security updates が PR を作る（Go モジュール）。Go 本体は手で直す（4 節） | PR をマージする（ルールセットで CI の成功が必須） | `go.mod` が変われば `deploy.yml` がデプロイする |
| B. 依存ライブラリ、Actions、cfn-lint の更新 | Dependabot version updates（`.github/dependabot.yml`。週 1 回、公開から 7 日たった版だけ） | PR が届く | Dependabot が PR を作る | PR をマージする | 同上（Actions は次の実行から使われる） |
| C. コードの静的解析 | CodeQL の default setup（Go と Actions。PR と週 1 回）、gosec（`ci.yml` の lint） | Code scanning alerts（Security タブとメール）、PR の失敗表示 | なし（Copilot Autofix が出れば参考にする） | 人が直した PR をマージする | 同上 |
| D. シークレットの混入 | Secret scanning と Push protection（リポジトリの設定。push の時点で止める） | Secret scanning alerts のメール | なし | 漏れた鍵を無効にして再発行し、SSM の値を更新する | SSM の値は次の呼び出しから使われる |
| E. ワークフローの危険な書き方 | zizmor（`security.yml`。PR・push・週 1 回） | PR の失敗表示。週 1 回の実行で見つかったら GitHub の通知メール（2 節） | なし | 人が直した PR をマージする | 次の実行から |
| F. IaC の設定ミス | checkov（`security.yml`。`template.yaml` と `infra/*.yaml`）と cfn-lint（`make cfn-lint`。`ci.yml` も同じコマンド） | 同上 | なし | 人が直した PR をマージする | `template.yaml` は `deploy.yml`、`infra/*.yaml` は手動デプロイ（`deploy-setup.md`） |
| G. AWS アカウントの設定 | `cmd/audit`（週 1 回。監査用ロールで読み取りだけ）。ルートの MFA とアクセスキー、IAM ユーザーのアクセスキー、CloudTrail、IAM Access Analyzer、スタックのドリフト | GitHub の通知メール（2 節。ログには件数だけを出す） | なし | 手元で `make audit` を実行して詳細を見て、人が直す（5 節） | 手動 |
| H. 公開エンドポイント | `cmd/audit` の中で、起床 API のルートが `POST /wake` だけで呼び出し制限が `template.yaml` のとおりか、ほかの API・REST API・Function URL・Lambda のリソースポリシーで外から呼べる入口がないかを確かめる（実際にリクエストは送らない）。起床 API の既定のエンドポイントが無効（攻撃を検知して自動停止したまま）なら、それも報告する | 同上 | なし | 同上 | 同上 |
| I. デプロイに使うロールの権限の過不足 | `make permcheck`（pre-commit と `ci.yml`。`docs/permission-check.md`） | コミットの失敗、PR の失敗表示 | `make permcheck` がその場で直す。リソースを消したあとの不要な権限は `permission-cleanup.yml` が PR を作る | PR をマージする（`permcheck` の成功が必須） | 手動デプロイ（`deploy-setup.md`） |

攻撃の検知と遮断（リクエストの急増など）は #6、料金の通知は #5 で扱う。この仕組みは「設定や依存に穴がないか」を定期的に確かめるもの。

## 2. 通知の流れ

- 週 1 回（月曜 9:17、日本時間）の `security.yml` が失敗したことは、GitHub の通知メールで知る。定期実行のワークフローが失敗すると、GitHub が cron の行を最後に書き換えた人にメールを送る。届くのは「ワークフローが失敗した」という決まった形の通知だけなので、どのチェックが失敗したかは実行結果の画面で見る。
  - メールが届くには、GitHub の Settings → Notifications → System → Actions で Email が有効になっている必要がある。
- 失敗があると `report` ジョブが、失敗したチェックの名前と、この文書の対応する節をジョブの要約（実行結果の画面の Summary）に書く。公開リポジトリなので、要約にはどのチェックが失敗したかだけを書き、中身はログで見る（下の「公開しない情報」）。
- lazy-home は Issues を無効にしている（Issue はこのリポジトリでは管理していない）ので、`report` ジョブは Issue を立てずに成功で終わる。ほかのジョブが失敗しているので、ワークフロー全体は失敗のままになり、通知メールは届く。リポジトリの Issues を有効にすると、失敗したジョブごとに `security` ラベルの Issue を立てる（`.github/scripts/report-security-issue.sh`。同じタイトルの Issue が開いていればコメントを足す）。
- 直すまでは、毎週同じ通知メールが届く。
- PR と master への push では `report` ジョブは動かない（PR の画面で失敗が見える）。security のジョブはルールセットの必須チェックにしていないので、失敗していてもマージはできる。修正版がない脆弱性で、関係のない PR まで止めないため。
- 手動で確かめるときは、Actions の画面で `security` を `Run workflow` する（`report` ジョブまで同じように動く。失敗の通知メールは、実行した人に届く）。

### 公開しない情報

lazy-home は public リポジトリなので、Actions のログとジョブの要約は誰でも読める（Issues を有効にすれば Issue も）。

- A〜F の結果は、公開されているコードから誰でも同じものを出せるので、そのままログに出してよい。
- G・H の結果（ルートの MFA の有無、残っているアクセスキー、ドリフトしたリソースなど）は外からは見えない情報なので、`cmd/audit` は既定で件数だけを出す。AWS のエラーの文面（ARN を含む）も出さない。詳細は手元で `make audit`（`-detail` 付き）を実行して見る。

## 3. 定期実行の 60 日停止

公開リポジトリでは、60 日間コミットがないと `schedule` のワークフローが自動で止まる。止まってしまうと、そのことを知らせる手段がない。

- 対策: `security.yml` の `activity` ジョブが、既定ブランチの最後のコミットから 45 日たっていたら失敗する（止まる 2 週間前に通知メールで知らせる）。通知が来て要約に `activity` があったら、Dependabot の PR をマージするなど、何か 1 つ master にコミットする。
- 止まってしまったら: Actions の画面で `security` ワークフローを `Enable workflow` で有効に戻す。

## 4. Dependabot が追えないものの更新

次のものは Dependabot が更新できない（dhi.io のイメージは認証が要る、ワークフローの `docker run` や `run:` に書いたバージョン、`go` ディレクティブなど）。govulncheck で Go 本体の脆弱性が出たときと、3 か月に 1 回程度、手で上げる。

| もの | 場所 | 上げ方 |
|---|---|---|
| Go 本体 | `go.mod` の `go` 行、`Dockerfile` のベースイメージ（タグと digest） | 両方を同じバージョンにする。CI は `go.mod` から Go を入れる |
| golangci-lint | `Dockerfile` の `GOLANGCI_LINT_VERSION`、`ci.yml` の `version` | 両方を合わせる |
| govulncheck | `security.yml` の `golang.org/x/vuln/cmd/govulncheck@...` | 新しいタグにする |
| zizmor / checkov | `security.yml` の `docker run` のイメージ | `docker buildx imagetools inspect <イメージ>:<タグ>` で digest を調べ、タグと digest を書き換える。手元で同じコマンドを動かして結果を確かめる |
| CloudFormation のリソーススキーマ | `tools/permcheck/schemas/` | `make permcheck-schemas` で取り直し、`make permcheck` で出た指摘を直す（`permission-check.md` 3 節） |

cfn-lint 専用のコンテナ（`tools/cfn-lint`）は、ベースが認証の要らない公開イメージなので、ベースイメージ（`Dockerfile` のタグと digest）も cfn-lint と依存（`requirements.txt`）も Dependabot が PR を作る。PR の CI（`template` ジョブの `make cfn-lint`）が新しい版で動くので、通ったらマージする。新しい指摘が出たら、テンプレートを直すか、理由を書いて除外する。

## 5. 問題が見つかったときの対応

- **A（govulncheck）**: 依存ライブラリなら、Dependabot の PR があればマージする。なければ `go get <module>@<修正版>` で上げる。Go 本体なら 4 節の手順で上げる。修正版がまだないときは、影響（呼ばれる経路）を確かめて Issue に書き、修正版を待つ。
- **E（zizmor）・F（checkov）**: ログの指摘を直す。この構成では受け入れると判断したものだけ、理由を書いて除外する（checkov は `.checkov.yaml`、zizmor は該当行の `# zizmor: ignore[<audit>]`）。
- **G・H（AWS の設定）**: 手元で `make audit` を実行して詳細を見る。
  - ドリフト: 誰かがコンソールなどで手で変えた。CloudFormation のコンソールでドリフトの差分を見て、テンプレートに合わせて戻す（必要なら、そのスタックを手順書どおりに再デプロイする）。
  - アクセスキー: 使われていないことを確かめて削除する。
  - ルートの MFA、CloudTrail: コンソールで有効にする。
  - Access Analyzer の検出結果: 外部に公開しているリソースを確かめ、意図しないものなら閉じる。意図したものなら、アーカイブルール（`infra/iam-roles.yaml`）に足す。
  - 起床 API の既定のエンドポイントが無効: 攻撃を検知して自動停止したまま（`docs/requirements.md` 8.3）。原因を確かめてから `docs/deploy-setup.md` 8.3 の手順で戻す。
  - 起床 API の設定、外から呼べる入口: 手で足された API、Function URL、リソースポリシーを消す。`template.yaml` を変えたなら `wakeSpec`（`cmd/audit/main.go`）も合わせる。
  - 「チェックを最後まで実行できませんでした」: 多くは監査用ロールの権限不足。`make audit` で AWS のエラーを見て、`infra/iam-roles.yaml` の `AuditRole` に読み取りの権限を足す。
  - 「ドリフト検出が失敗しました」（`Access denied for operation ...`）: ドリフト検出は監査用ロールの権限で各リソースを読む。そのリソースの種類の読み取りに要る権限（CloudFormation の公開スキーマの `handlers.read.permissions`）を `AuditRole` に足す。スタックに新しい種類のリソースを足したときも、同じように照らし合わせる。

## 6. AWS 側の準備（一度だけ）

監査用ロール `lazy-home-audit` と IAM Access Analyzer `lazy-home-external-access`（どちらも無料）は、ロールのスタック `lazy-home-iam-roles`（`infra/iam-roles.yaml`）にある。

1. ルートユーザーで、`deploy-setup.md` の 0.1 節の手順（CloudShell）でロールのスタックを更新する。コマンドは 0.1 節と同じで、費用の集計用のタグ `--tags project=lazy-home` も付ける（`docs/requirements.md` 6.4）。

   <!-- permcheck: role=root -->
   ```bash
   aws cloudformation deploy \
     --region ap-northeast-1 \
     --stack-name lazy-home-iam-roles \
     --template-file iam-roles.yaml \
     --capabilities CAPABILITY_NAMED_IAM \
     --tags project=lazy-home
   ```

   出力の `AuditRoleArn` を控える。
2. GitHub の Settings → Environments で `security-audit` を作る。Deployment branches は `master` だけにする（定期実行は既定ブランチで動く）。
3. Settings → Secrets and variables → Actions → Variables に、リポジトリの変数 `AWS_AUDIT_ROLE_ARN`（値は 1. の `AuditRoleArn`）を登録する。登録するまで `aws-audit` ジョブは飛ばされる。
4. 手元の `~/.aws/config` に監査用のプロファイルを足す（`source_profile` は作業用ロールのプロファイルと同じ）。

   ```ini
   [profile lazy-home-audit]
   role_arn = arn:aws:iam::<ACCOUNT_ID>:role/lazy-home-audit
   source_profile = default
   region = ap-northeast-1
   ```

5. 確かめる: `aws login` のあと `make audit` で詳細付きの結果が出ること。Actions の画面で `security` を `Run workflow` して、`aws-audit` ジョブが通ること。

監査用ロールは読み取りだけで、SSM の秘密の値とログの中身は読めない。ドリフト検出（`cloudformation:DetectStackDrift`）は API 上は書き込み扱いだが、リソースは変えない。

## 7. GitHub 側の設定

| 設定 | 状態 |
|---|---|
| Dependabot alerts / security updates | 有効 |
| Secret scanning / Push protection | 有効 |
| Code scanning（CodeQL default setup） | 有効にする（Go と Actions） |
| `master` のルールセット | PR 必須、`test` / `lint` / `template` / `permcheck` の成功が必須。`security.yml` のジョブは必須にしない |
| Actions の「Allow GitHub Actions to create and approve pull requests」（Settings → Actions → General → Workflow permissions） | 有効にする（`permission-cleanup.yml` が PR を作るため）。「Read repository contents and packages permissions」はそのままにする |
