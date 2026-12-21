# 定期セキュリティチェック

セキュリティチェックを定期的に自動で行い、問題があれば開発者に知らせる仕組み（external-brain の Issue #4）。
自動で直せるもの（依存ライブラリ）は Dependabot が修正の PR を作り、開発者は PR をマージするだけで反映できる。
自動で直せないものは通知までにして、この文書の手順で人が直す。

## 1. 領域ごとのフロー

| 領域 | 検知 | 通知 | 修正案 | 承認 | 反映 |
|---|---|---|---|---|---|
| A. 依存ライブラリと Go 本体の脆弱性 | Dependabot alerts（脆弱性の公開時）と、govulncheck（`security.yml`。PR・master への push・週 1 回） | Dependabot alerts のメール。週 1 回の govulncheck で見つかったら Issue | Dependabot security updates が PR を作る（Go モジュール）。Go 本体は手で直す（4 節） | PR をマージする（ルールセットで CI の成功が必須） | `go.mod` が変われば `deploy.yml` がデプロイする |
| B. 依存ライブラリと Actions の更新 | Dependabot version updates（`.github/dependabot.yml`。週 1 回、公開から 7 日たった版だけ） | PR が届く | Dependabot が PR を作る | PR をマージする | 同上（Actions は次の実行から使われる） |
| C. コードの静的解析 | CodeQL の default setup（Go と Actions。PR と週 1 回）、gosec（`ci.yml` の lint） | Code scanning alerts（Security タブとメール）、PR の失敗表示 | なし（Copilot Autofix が出れば参考にする） | 人が直した PR をマージする | 同上 |
| D. シークレットの混入 | Secret scanning と Push protection（リポジトリの設定。push の時点で止める） | Secret scanning alerts のメール | なし | 漏れた鍵を無効にして再発行し、SSM の値を更新する | SSM の値は次の呼び出しから使われる |
| E. ワークフローの危険な書き方 | zizmor（`security.yml`。PR・push・週 1 回） | PR の失敗表示。週 1 回の実行で見つかったら Issue | なし | 人が直した PR をマージする | 次の実行から |
| F. IaC の設定ミス | checkov（`security.yml`。`template.yaml` と `infra/*.yaml`）と cfn-lint（`ci.yml`） | 同上 | なし | 人が直した PR をマージする | `template.yaml` は `deploy.yml`、`infra/*.yaml` は手動デプロイ（`deploy-setup.md`） |
| G. AWS アカウントの設定 | `cmd/audit`（週 1 回。監査用ロールで読み取りだけ）。ルートの MFA とアクセスキー、IAM ユーザーのアクセスキー、CloudTrail、IAM Access Analyzer、スタックのドリフト | Issue（件数だけ。2 節） | なし | 手元で `make audit` を実行して詳細を見て、人が直す（5 節） | 手動 |
| H. 公開エンドポイント | `cmd/audit` の中で、起床 API のルートが `POST /wake` だけで呼び出し制限が `template.yaml` のとおりか、ほかの API・REST API・Function URL・Lambda のリソースポリシーで外から呼べる入口がないかを確かめる（実際にリクエストは送らない）。起床 API の既定のエンドポイントが無効（攻撃を検知して自動停止したまま）なら、それも報告する | 同上 | なし | 同上 | 同上 |

攻撃の検知と遮断（リクエストの急増など）は #6、料金の通知は #5 で扱う。この仕組みは「設定や依存に穴がないか」を定期的に確かめるもの。

## 2. 通知の流れ

- 週 1 回（月曜 9:17、日本時間）の `security.yml` で失敗したジョブごとに、タスク管理用の非公開リポジトリ snoozers/external-brain に `security` ラベルの Issue を立てる（`.github/scripts/report-security-issue.sh`）。タイトルは `lazy-home: セキュリティチェック: …` で、新しく立てるときは `project:lazy-home` と `status:inbox` も付ける（週次の triage に載る）。同じタイトルの Issue が開いていれば、新しく立てずにコメントを足す。直したら Issue を閉じる。
- lazy-home は public で Issues を無効にしている。`github.token` では別のリポジトリに書けないので、external-brain への起票には Secret `SECURITY_ISSUE_TOKEN`（7 節）を使う。
- PR と master への push では Issue を立てない（PR の画面で失敗が見える）。security のジョブはルールセットの必須チェックにしていないので、失敗していてもマージはできる。修正版がない脆弱性で、関係のない PR まで止めないため。
- 定期実行が失敗すると、GitHub からも cron を最後に書き換えた人にメールが届く。
- 手動で確かめるときは、Actions の画面で `security` を `Run workflow` する（Issue の起票まで同じように動く）。

### 公開しない情報

lazy-home は public リポジトリなので、Actions のログは誰でも読める。Issue は非公開の external-brain に立てるが、本文はログと同じ内容（失敗したジョブと実行結果のリンク）にとどめる。

- A〜F の結果は、公開されているコードから誰でも同じものを出せるので、そのままログに出してよい。
- G・H の結果（ルートの MFA の有無、残っているアクセスキー、ドリフトしたリソースなど）は外からは見えない情報なので、`cmd/audit` は既定で件数だけを出す。AWS のエラーの文面（ARN を含む）も出さない。詳細は手元で `make audit`（`-detail` 付き）を実行して見る。

## 3. 定期実行の 60 日停止

公開リポジトリでは、60 日間コミットがないと `schedule` のワークフローが自動で止まる。止まってしまうと、そのことを知らせる手段がない。

- 対策: `security.yml` の `activity` ジョブが、既定ブランチの最後のコミットから 45 日たっていたら失敗して Issue を立てる（止まる 2 週間前に知らせる）。Issue が届いたら、Dependabot の PR をマージするなど、何か 1 つ master にコミットする。
- 止まってしまったら: Actions の画面で `security` ワークフローを `Enable workflow` で有効に戻す。

## 4. Dependabot が追えないものの更新

次のものは Dependabot が更新できない（dhi.io のイメージは認証が要る、ワークフローの `docker run` や `run:` に書いたバージョン、`go` ディレクティブなど）。govulncheck で Go 本体の脆弱性が出たときと、3 か月に 1 回程度、手で上げる。

| もの | 場所 | 上げ方 |
|---|---|---|
| Go 本体 | `go.mod` の `go` 行、`Dockerfile` のベースイメージ（タグと digest） | 両方を同じバージョンにする。CI は `go.mod` から Go を入れる |
| golangci-lint | `Dockerfile` の `GOLANGCI_LINT_VERSION`、`ci.yml` の `version` | 両方を合わせる |
| SAM CLI | `ci.yml` と `deploy.yml` の `version` | 両方を合わせる |
| govulncheck | `security.yml` の `golang.org/x/vuln/cmd/govulncheck@...` | 新しいタグにする |
| zizmor / checkov | `security.yml` の `docker run` のイメージ | `docker buildx imagetools inspect <イメージ>:<タグ>` で digest を調べ、タグと digest を書き換える。手元で同じコマンドを動かして結果を確かめる |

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
| `master` のルールセット | PR 必須、`test` / `lint` / `sam` の成功が必須。`security.yml` のジョブは必須にしない |
| Issues | 無効（通知は external-brain に起票する） |
| Secret `SECURITY_ISSUE_TOKEN` | external-brain に起票するための fine-grained PAT（下記） |

### external-brain に起票するトークン

1. GitHub の Settings → Developer settings → Personal access tokens → Fine-grained tokens で新しいトークンを作る。
   - Resource owner: `snoozers`
   - Repository access: Only select repositories → `snoozers/external-brain` だけ
   - Permissions: Repository permissions の Issues を Read and write（Metadata の Read は自動で付く）。ほかは付けない。
   - Expiration: 1 年以内。期限の前にカレンダーなどで更新を忘れないようにする。
2. lazy-home の Settings → Secrets and variables → Actions → Secrets に、リポジトリの Secret `SECURITY_ISSUE_TOKEN` として登録する。
3. 確かめる: Actions の画面で `security` を `Run workflow` する。何か失敗していれば external-brain に Issue が立つ（何も失敗していなければ `report` ジョブは飛ばされる）。

トークンが切れたり未登録だったりすると、`report` ジョブが `GH_TOKEN がありません` か認証エラーで失敗する。そのときも GitHub から定期実行の失敗のメールは届く（2 節）。
