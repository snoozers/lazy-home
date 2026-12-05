# デプロイの準備（AWS 側で一度だけ行う作業）

起床 API は GitHub Actions（`.github/workflows/deploy.yml`）から AWS にデプロイする。GitHub Actions は OIDC で IAM ロールを引き受けるので、長期のアクセスキーは作らない。この手順は Plans.md のタスク 2.3 でユーザーが行う。

- リージョン: `ap-northeast-1`
- スタックは 3 つに分ける。

| スタック | テンプレート | デプロイする人 | 中身 |
|---|---|---|---|
| `lazy-home-iam-roles` | `infra/iam-roles.yaml` | ルートユーザーが CloudShell で手動で | 手作業用の IAM ロール `lazy-home-operator` と閲覧用ロール `lazy-home-viewer`（どちらも MFA 必須）、`lazy-home` ユーザーに常時付ける最小限の権限 |
| `lazy-home-bootstrap` | `infra/bootstrap.yaml` | 人が作業用ロールで手動で | GitHub の OIDC プロバイダ、デプロイ用 IAM ロール `github-actions-lazy-home-deploy` とその権限 |
| `lazy-home` | `template.yaml` | GitHub Actions（master への push） | 起床 API（HTTP API、Lambda、ロググループ）。SAM の成果物置き場として `aws-sam-cli-managed-default` スタックも自動で作られる |

デプロイ用ロールを GitHub Actions からデプロイすると、ロールが自分の権限を広げられてしまう。そのため準備用スタックは人が作業用ロールで手動でデプロイする。作業用ロールのスタックも同じ理由で、ルートユーザーだけがデプロイする。

- 以下の `<ACCOUNT_ID>` は自分の AWS アカウント ID（12 桁）に置き換える。
- SSM の秘密と GitHub の変数はテンプレートにできない（CloudFormation は SecureString を作れず、秘密をテンプレートに書かないため）。4 節以降で手動で登録する。

## 0. 作業用ロールを用意する

人の手作業（この手順の 1〜5 節、準備用スタックの更新、SSM の値の変更）は、作業用ロール `lazy-home-operator` で行う。ルートユーザーでは作業しない。IAM ユーザーに権限を付けたり外したりもしない。

- IAM ユーザー `lazy-home` が常時持つ権限は、作業用ロール・閲覧用ロールを引き受けることと自分の MFA の管理、`aws login` に必要な AWS 管理ポリシー `SignInLocalDevelopmentAccess` だけ。アクセスキーは作らない。
- コンソールで画面を眺めるだけのときは、閲覧用ロール `lazy-home-viewer`（AWS 管理ポリシー `ViewOnlyAccess`）を使う。設定や一覧は見られるが、データの中身（SSM の値、S3 のオブジェクトなど）は読めない。
- 作業用ロール・閲覧用ロールは、MFA を通してサインインしたときだけ引き受けられる（信頼ポリシーの `aws:MultiFactorAuthPresent`）。CLI では `aws login` でサインインする。`aws login` の認証情報はこの条件を満たす。
- 作業用ロールの権限で作れる・変えられる IAM の対象は、GitHub 用の OIDC プロバイダ、デプロイ用ロール、関数のロールの権限境界だけ。ほかに `/lazy-home/*` の SSM パラメータを登録できる。`AdministratorAccess` や `IAMFullAccess` は付けない。中身は `infra/iam-roles.yaml` が正本。

### 0.1 ロールのスタックをデプロイする（最初の一度と、ロールの権限を変えるときだけ）

ロールのスタック `lazy-home-iam-roles` は、作業用ロール・閲覧用ロール自身と、`lazy-home` ユーザーに付く権限を含む。作業用ロールに自分の権限を広げさせないため、このスタックだけはルートユーザーでデプロイする（AWS コンソールの CloudShell で、`infra/iam-roles.yaml` をアップロードして実行する）。

```bash
aws cloudformation deploy \
  --region ap-northeast-1 \
  --stack-name lazy-home-iam-roles \
  --template-file iam-roles.yaml \
  --capabilities CAPABILITY_NAMED_IAM \
  --tags project=lazy-home
```

`--tags project=lazy-home` は費用の集計用のタグ。lazy-home のリソースにはすべて付ける（`docs/requirements.md` 6.4）。スタックに付けたタグは、タグを付けられる中のリソースすべてに広がる。

作られるもの:

- 作業用ロール `lazy-home-operator`：`lazy-home` ユーザーが MFA 付きでだけ引き受けられる。セッションは最長 1 時間
- 閲覧用ロール `lazy-home-viewer`：`ViewOnlyAccess` に加え、`/lazy-home/*` の SSM の値を読む操作を明示的に拒否している。引き受けの条件は作業用ロールと同じ
- マネージドポリシー `lazy-home-iam-roles-user`：`lazy-home` ユーザーに付く。作業用ロール・閲覧用ロールを引き受ける権限と、自分の MFA デバイスの管理（無効化・削除は MFA 付きのサインインからだけ）

`SignInLocalDevelopmentAccess` はこのスタックの外で `lazy-home` ユーザーに付けてある。外さない。

ロールを削除して作り直したときは、手元の CLI が保存している古いロールの一時認証情報（`~/.aws/cli/cache`）が使えなくなり、`InvalidClientTokenId` になる。`rm -rf ~/.aws/cli/cache` で消すか、1 時間待つ。

### 0.2 CLI の設定（手元で一度だけ）

`~/.aws/config` に、作業用ロールを引き受けるプロファイルを足す。`source_profile` には、`aws login` でサインインするプロファイル（`login_session` があるもの）を書く。

```ini
[profile lazy-home-operator]
role_arn = arn:aws:iam::<ACCOUNT_ID>:role/lazy-home-operator
source_profile = default
region = ap-northeast-1

[profile lazy-home-viewer]
role_arn = arn:aws:iam::<ACCOUNT_ID>:role/lazy-home-viewer
source_profile = default
region = ap-northeast-1
```

コンソールでは、`lazy-home` でサインイン（MFA を通す）したあと、右上のメニューの「ロールの切り替え」でアカウント ID とロール名（`lazy-home-viewer` か `lazy-home-operator`）を入れて切り替える。

### 0.3 作業を始めるとき

```bash
aws login                                   # ブラウザで lazy-home としてサインインする（MFA を通す）
export AWS_PROFILE=lazy-home-operator
aws sts get-caller-identity                 # Arn が assumed-role/lazy-home-operator/... になっていること
```

以降の節のコマンドは、この状態で実行する。作業が終わったらシェルを閉じる（ロールのセッションは 1 時間で切れる）。

- SecureString は既定のキー（`aws/ssm`）で暗号化するので、KMS の権限は要らない。
- `ssm:GetParameter` は、あとで合言葉を AwakeSync に入れるときに値を確かめるためのもの。
- `iam:ListEntitiesForPolicy` は、CloudFormation が権限境界のポリシーを読み取る・更新する・削除する（失敗時のロールバックを含む）ときに使う。抜けていると、ロールバックで境界のポリシーを消せずスタックが `UPDATE_ROLLBACK_FAILED` になる。
- 作業用ロールの権限は対象をデプロイ用ロールなどに絞っているが、それでも強い。ロールを作り（信頼ポリシーはこのとき決まる）、インラインポリシーを付けられるので、その気になれば自分が引き受けられるロールを作って権限を広げられる。CloudFormation は呼び出し元の権限でロールを作るため、これより弱くはできない。だから常時の権限にはせず、MFA 付きでロールを引き受けたときだけ使えるようにしている。
- 信頼ポリシーの更新（`iam:UpdateAssumeRolePolicy`）は初回の作成には要らないので入れていない。リポジトリ名やブランチを変えて 2 節を流し直すときだけ、ルートユーザーで `infra/iam-roles.yaml` に一時的に足して 0.1 節を流し、終わったら戻す。

## 1. 手動で作った OIDC プロバイダがあれば削除する

同じ URL（`token.actions.githubusercontent.com`）のプロバイダはアカウントに 1 つしか作れない。手動で作ったものが残っていると、2 節のデプロイが失敗する。まだ何からも参照していなければ削除してよい。

```bash
aws iam list-open-id-connect-providers
```

```bash
aws iam delete-open-id-connect-provider \
  --open-id-connect-provider-arn arn:aws:iam::<ACCOUNT_ID>:oidc-provider/token.actions.githubusercontent.com
```

## 2. 準備用スタックをデプロイする

```bash
aws cloudformation deploy \
  --region ap-northeast-1 \
  --stack-name lazy-home-bootstrap \
  --template-file infra/bootstrap.yaml \
  --capabilities CAPABILITY_NAMED_IAM \
  --tags project=lazy-home
```

タグ付きでデプロイするには、作業用ロールにこのスタックの `cloudformation:TagResource` / `UntagResource` が要る（`infra/iam-roles.yaml` の `BootstrapStackTags`）。足す前のロールで流すと `AccessDenied` になるので、先に 0.1 節を流す。タグを付け外しするとき、CloudFormation は各リソースの今のタグを読むので、`iam:ListOpenIDConnectProviderTags` / `ListRoleTags` / `ListPolicyTags` も要る。

権限が足りずに `UPDATE_ROLLBACK_FAILED` になったときの戻し方（ロールバックも同じ権限で動くので、権限を直すまでは戻らない）:

1. ルートで、足りない権限を足した `infra/iam-roles.yaml` を 0.1 節のコマンドで流す
2. 作業用ロールでロールバックを続け、`UPDATE_ROLLBACK_COMPLETE` になるまで待つ

   ```bash
   aws cloudformation continue-update-rollback --region ap-northeast-1 --stack-name lazy-home-bootstrap
   aws cloudformation describe-stacks --region ap-northeast-1 --stack-name lazy-home-bootstrap --query "Stacks[0].StackStatus" --output text
   ```

3. 作業用ロールで、この節のコマンドをもう一度流す

作られるもの（中身は `infra/bootstrap.yaml` が正本）:

- GitHub の OIDC プロバイダ（URL `https://token.actions.githubusercontent.com`、対象者 `sts.amazonaws.com`）
- 関数のロールの権限境界 `lazy-home-wake-function-boundary`（マネージドポリシー）
  - 関数のロールが持てる権限の上限。許すのは `/lazy-home/*` の `ssm:GetParameters` と、自分のロググループへの書き込みだけ。
  - `template.yaml` の関数に `PermissionsBoundary` として付ける。デプロイ用ロールからは変更できない。
- デプロイ用 IAM ロール `github-actions-lazy-home-deploy`
  - 信頼ポリシー: `token.actions.githubusercontent.com:sub` が `repo:snoozers/lazy-home:ref:refs/heads/master` と完全一致（`StringEquals`）のときだけ引き受けられる。ほかのブランチ、PR、フォークからは引き受けられない。デプロイのジョブに GitHub の environment を付けると `sub` が `repo:snoozers/lazy-home:environment:<名前>` に変わって合わなくなるので、付けない。
  - 権限: アプリのスタック（`lazy-home`）と SAM の成果物バケット、関数 `lazy-home-wake`、HTTP API、ロググループ `/aws/lambda/lazy-home-wake`、関数のロール `lazy-home-WakeFunctionRole-*` の操作に絞っている。関数のロールに付けられるマネージドポリシーは `AWSLambdaBasicExecutionRole` だけで、`iam:PassRole` は Lambda へ渡すときだけ。デプロイ用ロール自身は対象に入らないので、自分の権限は広げられない。
  - 関数のロールを作る・ポリシーを付ける・権限境界を付ける操作は、そのロールに権限境界 `lazy-home-wake-function-boundary` が付いているときだけできる。権限境界を外す操作は持たない。そのため、関数のロールに強い権限を付けて関数のコードを差し替え、アカウントの権限を広げることはできない。
  - 関数を API Gateway を通さずに動かす操作（直接の実行、関数 URL の作成、API Gateway 以外への実行許可の追加）は明示的に禁止している。

権限を変えるとき（初回のデプロイで `AccessDenied` が出て足りない操作を足すときなど）は、`infra/bootstrap.yaml` を直して同じコマンドを流す。足すのはエラーに出た操作だけにし、リソースを絞る。

`template.yaml` の変更が準備用スタックの変更（新しい権限や権限境界）に依存するときは、**先にこの節で準備用スタックを更新してから**、`template.yaml` の変更を master にマージする。逆にすると、master へのマージで動くデプロイが権限不足で失敗する。

- 例: `deploy.yml` の `sam deploy` の `--tags project=lazy-home` は、デプロイ用ロールの `cloudformation:TagResource` / `UntagResource`（`CloudFormationAppStackTags`）に依存する。反映の順番は、0.1 節（ルート）→ この節（作業用ロール）→ master へのマージ。

## 3. GitHub にロール ARN を登録する

スタックの出力からロール ARN を取り出す。

```bash
aws cloudformation describe-stacks \
  --region ap-northeast-1 \
  --stack-name lazy-home-bootstrap \
  --query "Stacks[0].Outputs[?OutputKey=='DeployRoleArn'].OutputValue" \
  --output text
```

ARN は秘密ではないので、シークレットではなく Actions の変数に置く。登録するまでデプロイのジョブは動かない（スキップされる）。

```bash
gh variable set AWS_DEPLOY_ROLE_ARN \
  --repo snoozers/lazy-home \
  --body "arn:aws:iam::<ACCOUNT_ID>:role/github-actions-lazy-home-deploy"
```

画面で登録する場合は、リポジトリの Settings → Secrets and variables → Actions → Variables。

## 4. SSM に秘密を登録する（仕様 7.3 の 6 つ）

すべて SecureString で、暗号化のキーは既定（AWS マネージドキー `aws/ssm`）のままにする。既定のキーなら Lambda のロールに KMS の権限を足さなくてよい。

| パラメータ名 | 中身 |
|---|---|
| `/lazy-home/wake/token` | AwakeSync に設定する合言葉 |
| `/lazy-home/switchbot/token` | SwitchBot のトークン |
| `/lazy-home/switchbot/secret` | SwitchBot のクライアントシークレット |
| `/lazy-home/switchbot/curtain-open-scene-id` | カーテンを開けるシーンの ID（下の 5 で調べる） |
| `/lazy-home/line/channel-access-token` | LINE のチャネルアクセストークン |
| `/lazy-home/line/user-id` | 通知先の LINE ユーザー ID |

合言葉は十分に長いランダム文字列にする（例: `openssl rand -hex 32` の出力）。AwakeSync にも同じ値を入れる。

値をシェルの履歴に残さないよう、入力を伏せて読み込んでから登録する。パラメータごとに名前を変えて繰り返す。

```bash
printf 'value: '; read -rs V; echo
aws ssm put-parameter --region ap-northeast-1 --type SecureString \
  --name /lazy-home/switchbot/token --value "$V"
unset V
```

値を変えるときは `--overwrite` を付ける。登録できたかどうかは、値を出さずに名前だけで確かめる。

```bash
aws ssm describe-parameters --region ap-northeast-1 \
  --parameter-filters "Key=Name,Option=BeginsWith,Values=/lazy-home/" \
  --query "Parameters[].Name"
```

## 5. カーテンを開けるシーンの ID を調べる

SwitchBot アプリで、カーテンを開けるシーン（手動実行のもの）を先に作っておく。そのうえで `GET /v1.1/scenes` を呼ぶと、シーンの一覧が ID つきで返る。Mac に入っている `curl` と `openssl` だけで呼べる。

```bash
printf 'SwitchBot token: '; read -rs SB_TOKEN; echo
printf 'SwitchBot secret: '; read -rs SB_SECRET; echo
t=$(( $(date +%s) * 1000 ))
nonce=$(uuidgen)
sign=$(printf '%s' "${SB_TOKEN}${t}${nonce}" | openssl dgst -sha256 -hmac "$SB_SECRET" -binary | base64)
curl -sS https://api.switch-bot.com/v1.1/scenes \
  -H "Authorization: $SB_TOKEN" -H "t: $t" -H "nonce: $nonce" -H "sign: $sign"
echo
unset SB_TOKEN SB_SECRET sign
```

シェルの履歴には残らないが、`openssl` と `curl` が動いている一瞬だけ、トークンとシークレットが同じ Mac の `ps` から見える。ほかの人が使っていない自分の Mac で実行する。

返ってきた `body` の中から、目当ての `sceneName` の `sceneId` を `/lazy-home/switchbot/curtain-open-scene-id` に登録する。`statusCode` が 100 以外なら、トークンかシークレットが違う。

## 6. 初回のデプロイ

ロール ARN を登録したあとで、GitHub の Actions タブから `deploy` ワークフローを手動で実行する（`Run workflow`、ブランチは master）。以降は master への push で、Go とテンプレートのファイルが変わったときだけ動く。ジョブの最後に、AwakeSync に設定する URL（`WakeUrl`）が出る。

初回の作成が途中で失敗すると、スタック `lazy-home` は `ROLLBACK_COMPLETE`（中身は空）になり、そのままでは更新できない。原因（権限が足りないなら 2 節のテンプレート）を直してから、空のスタックを削除して再実行する。

```bash
aws cloudformation delete-stack --region ap-northeast-1 --stack-name lazy-home
```

```bash
aws cloudformation wait stack-delete-complete --region ap-northeast-1 --stack-name lazy-home
```

## 7. 後片付け

権限の付け外しはないので、後片付けは要らない。作業用ロールのセッションは 1 時間で切れる。以降のデプロイは GitHub Actions がデプロイ用ロールで行う。準備用スタックを更新するとき（2 節）や SSM の値を変えるときは、0.3 節の手順で作業用ロールを引き受けてから行う。

ルートユーザーを使うのは、ロールのスタック `lazy-home-iam-roles` を更新するとき（0.1 節）と、ルートユーザーにしかできない作業のときだけ。
