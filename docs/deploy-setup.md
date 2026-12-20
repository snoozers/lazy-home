# デプロイの準備（AWS 側で一度だけ行う作業）

起床 API は GitHub Actions（`.github/workflows/deploy.yml`）から AWS にデプロイする。GitHub Actions は OIDC で IAM ロールを引き受けるので、長期のアクセスキーは作らない。この手順はユーザーが行う。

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
- 作業用ロールの権限で作れる・変えられる IAM の対象は、GitHub 用の OIDC プロバイダ、デプロイ用ロール、関数のロールの権限境界だけ。ほかに `/lazy-home/*` の SSM パラメータを登録できる。アプリのスタック `lazy-home` は、読む（`DescribeStacks` / `DescribeStackResource`。8.2・8.3 で使う）ことと、初回の作成に失敗した空のスタックを消す（6 節）ことだけができ、変更はできない。`AdministratorAccess` や `IAMFullAccess` は付けない。中身は `infra/iam-roles.yaml` が正本。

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
- 停止用 Lambda（`lazy-home-guard`、8 節）のロールの権限境界 `lazy-home-guard-function-boundary`
  - 許すのは、起床 Lambda の予約同時実行数の変更（`lambda:PutFunctionConcurrency`）、HTTP API の更新（`apigateway:PATCH`）、`/lazy-home/line/*` の読み取り、自分のロググループへの書き込みだけ。
  - デプロイ用ロールは、`lazy-home-GuardFunctionRole-*` にこの境界が付いているときだけ権限を与えられる（起床 Lambda のロールと同じ作り）。境界は関数ごとに分けていて、起床 Lambda のロールに停止用の境界を付けることはできない。
  - デプロイ用ロールは、通知先のトピック `lazy-home-alerts`、名前が `lazy-home-` で始まる CloudWatch アラーム、停止用 Lambda とそのロググループも扱える。トピックに足せる購読は、停止用 Lambda と email だけ（email のアドレスは SSM の `/lazy-home/alert/email` から読み、そのパラメータだけを読める）。停止用 Lambda を SNS 以外から動かす操作（直接の実行、関数 URL、SNS 以外への実行許可の追加）は禁止している。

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

## 8. 攻撃の検知と対処（自動停止）

仕様は `docs/requirements.md`「8. 攻撃の検知と対処」。API へのリクエストが急増すると、SNS トピック `lazy-home-alerts` に通知が届き、メールと LINE（停止用 Lambda `lazy-home-guard` が転送）で知らせる。5 分間に 150 件以上になると、停止用 Lambda が起床 API を止める。

### 8.1 入れるときの順番（最初の一度）

権限と通知先のアドレスが先に要るので、次の順に行う。逆にすると、デプロイが権限不足か、パラメータが無くて失敗する。

1. ルートユーザーで、ロールのスタックを更新する（0.1 節のコマンド）。作業用ロールが、停止用の権限境界を作り、SSM にアドレスを登録し、止めた状態から戻せるようになる。
2. 作業用ロールで、下の 8.2 の 1. で通知先のメールアドレスを SSM に登録する。
3. 作業用ロールで、準備用スタックを更新する（2 節のコマンド）。停止用の権限境界ができ、デプロイ用ロールの権限が増える。権限が足りずに `UPDATE_ROLLBACK_FAILED` になったら、2 節の戻し方（ルートで 1. を直して流し直す → ロールバックを続ける → もう一度流す）に従う。
4. アプリのスタックの変更を master にマージする。GitHub Actions がトピック、アラーム、停止用 Lambda、メールの購読をデプロイする。
5. 下の 8.2 の 2. で、届いた確認のメールから購読を確定する。

### 8.2 メールの購読

メールの購読は `template.yaml` の `AlertEmailSubscription` でスタックが管理する。アドレスはリポジトリと CI に置かず、SSM の String パラメータ `/lazy-home/alert/email` に置いて、デプロイのときに CloudFormation が読む（SecureString は `AWS::SNS::Subscription` から読めないため String にする。値を読めるのは作業用ロールとデプロイ用ロールで、閲覧用・監査用ロールには読ませない）。

手で `aws sns subscribe` した購読は、監査（`make audit`）で `AlertTopic` のドリフトとして報告される。購読はこの節の手順で足し、手では足さない。

1. 作業用ロールで、アドレスを SSM に登録する（値は出力されない）。

```bash
printf 'email: '; read -r EMAIL
aws ssm put-parameter --region ap-northeast-1 --type String --name /lazy-home/alert/email --value "$EMAIL"
unset EMAIL
```

2. デプロイが終わると確認のメールが届くので、本文のリンクを開いて確定する。リンクは 48 時間で切れ、確定されなかった購読は SNS が消すので、すぐに開く。

3. 確定できたかを、アドレスを出さずに確かめる。email の購読が 1 つだけで、`PendingConfirmation` でなく、スタックの `AlertEmailSubscription` の ID と同じ ARN であればよい。

```bash
TOPIC_ARN=$(aws cloudformation describe-stacks --region ap-northeast-1 --stack-name lazy-home \
  --query "Stacks[0].Outputs[?OutputKey=='AlertTopicArn'].OutputValue" --output text)
aws sns list-subscriptions-by-topic --region ap-northeast-1 --topic-arn "$TOPIC_ARN" \
  --query "Subscriptions[].[Protocol,SubscriptionArn]" --output table
aws cloudformation describe-stack-resource --region ap-northeast-1 --stack-name lazy-home \
  --logical-resource-id AlertEmailSubscription --query "StackResourceDetail.PhysicalResourceId" --output text
```

SNS の購読にはタグを付けられない（`project=lazy-home` のタグの対象外）。購読そのものに料金はかからない。

**アドレスを変えるとき**: パラメータの値を変えただけでは、購読は変わらない（CloudFormation は SSM の値の変化を検出しない）。1. のコマンドに `--overwrite` を付けて書き換え、`template.yaml` の `AlertEmailSubscription` の論理 ID を変える変更を master にマージする。新しいアドレスの購読ができ、古い購読はデプロイの最後に消える。新しいアドレスには確定するまで届かないので、すぐに 2.・3. を行う。

#### 8.2.1 手で登録した購読から移す（一度だけ）

以前は、メールの購読を手で `aws sns subscribe` していた。スタックの管理に移すときは、次の順に行う。同じアドレスの購読がすでにあると、スタックの購読がどう作られるか（既存のものを引き取るのか、作成に失敗するのか）が公開の文書に書かれていないので、手で付けた購読は**マージの直前に**外す。外してから確定するまでの数分はメールが届かないが、LINE への転送と自動停止（停止用 Lambda の購読）は止まらない。二重に届く期間はできない。

1. 作業用ロールで、8.2 の 1. でアドレスを SSM に登録する。
2. 作業用ロールで、準備用スタックを更新する（2 節のコマンド）。デプロイ用ロールに、email の購読の作成と、このパラメータの読み取りの権限が増える。
3. マージの直前に、手で付けたメールの購読を外す（停止用 Lambda の購読は外さない）。

```bash
TOPIC_ARN=$(aws cloudformation describe-stacks --region ap-northeast-1 --stack-name lazy-home \
  --query "Stacks[0].Outputs[?OutputKey=='AlertTopicArn'].OutputValue" --output text)
aws sns list-subscriptions-by-topic --region ap-northeast-1 --topic-arn "$TOPIC_ARN" \
  --query "Subscriptions[?Protocol=='email'].SubscriptionArn" --output text
# 上で出た ARN（1 つ）を指定する
aws sns unsubscribe --region ap-northeast-1 --subscription-arn "<ARN>"
```

4. `template.yaml` の変更を master にマージし、GitHub Actions のデプロイが終わるのを待つ。
5. 8.2 の 2.・3. で、確定して確かめる。
6. 8.5 の warning のアラームで、メールと LINE の両方に届くことを確かめる。
7. `make audit` で、「スタックのドリフト」に `AlertTopic` が出ないことを確かめる。

デプロイが失敗したら、スタックは元に戻るがメールの購読は無いままになる。直すまでの間は、作業用ロールで手で購読し直してよい（`aws sns subscribe --protocol email`。作業用ロールは email の購読だけを登録できる）。その場合、もう一度デプロイする前に、3. でまた外す。

### 8.3 止まったときに戻す

LINE に「起床 API を止めました」と届いたら、まず CloudWatch のメトリクスやロググループで、どれだけ呼ばれたかを確かめる。合言葉が漏れた疑いがあれば、戻す前に 8.4 で入れ替える。

止めた状態は CloudFormation の外での変更なので、デプロイしても元に戻らない。作業用ロールで次の 2 つを行う（1 行目の API の ID は、アプリのスタックの読み取り権限 `AppStackRead` で引く）。

```bash
API_ID=$(aws cloudformation describe-stack-resource --region ap-northeast-1 --stack-name lazy-home \
  --logical-resource-id WakeHttpApi --query "StackResourceDetail.PhysicalResourceId" --output text)

# HTTP API の既定のエンドポイントを有効に戻す
aws apigatewayv2 update-api --region ap-northeast-1 --api-id "$API_ID" --no-disable-execute-api-endpoint

# 起床 Lambda の予約同時実行数（0）を外す
aws lambda delete-function-concurrency --region ap-northeast-1 --function-name lazy-home-wake
```

戻ったかどうかは、合言葉を付けずに `WakeUrl`（6 節）へ `POST` して 401 が返ることで確かめる（カーテンは開かない）。

```bash
curl -sS -o /dev/null -w '%{http_code}\n' -X POST "<WakeUrl>"
```

攻撃が続いているうちに戻すと、また止まる。

戻さずにいると、週 1 回の監査（`docs/security-checks.md`）が「起床 API の既定のエンドポイントが無効」を報告して Issue が立つ。戻したら、その Issue を閉じる。

### 8.4 合言葉を入れ替える

漏れた疑いがあるときは、新しい合言葉を作って 4 節の手順で `/lazy-home/wake/token` に `--overwrite` で登録し、AwakeSync の設定も同じ値に変える。

起床 Lambda は読み込んだ設定を実行環境が生きている間使い回すので、実行環境が作り直されるまでは古い合言葉も通る。止めている間は Lambda が動かないので、止めた状態のまま入れ替えておく。

### 8.5 動作を確かめる

アラームの状態を手で「超えた」にすると、実際にリクエストを流さずに通知と停止を確かめられる。停止のアラーム（`lazy-home-api-requests-stop`）で試すと本当に止まるので、終わったら 8.3 で戻す。

```bash
aws cloudwatch set-alarm-state --region ap-northeast-1 --alarm-name lazy-home-api-requests-warning \
  --state-value ALARM --state-reason "動作確認"
```

アラームは次の評価（1 分ほど）で実際の値に合わせた状態に戻る。
