# デプロイの準備（AWS 側で一度だけ行う作業）

起床 API は GitHub Actions（`.github/workflows/deploy.yml`）から AWS にデプロイする。GitHub Actions は OIDC で IAM ロールを引き受けるので、長期のアクセスキーは作らない。この手順は Plans.md のタスク 2.3 でユーザーが行う。

- リージョン: `ap-northeast-1`
- スタックは 2 つに分ける。

| スタック | テンプレート | デプロイする人 | 中身 |
|---|---|---|---|
| `lazy-home-bootstrap` | `infra/bootstrap.yaml` | 人が手元から手動で | GitHub の OIDC プロバイダ、デプロイ用 IAM ロール `github-actions-lazy-home-deploy` とその権限 |
| `lazy-home` | `template.yaml` | GitHub Actions（master への push） | 起床 API（HTTP API、Lambda、ロググループ）。SAM の成果物置き場として `aws-sam-cli-managed-default` スタックも自動で作られる |

デプロイ用ロールを GitHub Actions からデプロイすると、ロールが自分の権限を広げられてしまう。そのため準備用スタックだけは人が手動でデプロイする。

- 以下の `<ACCOUNT_ID>` は自分の AWS アカウント ID（12 桁）に置き換える。
- SSM の秘密と GitHub の変数はテンプレートにできない（CloudFormation は SecureString を作れず、秘密をテンプレートに書かないため）。4 節以降で手動で登録する。

## 0. 作業する IAM ユーザーに一時的な権限を付ける

ルートユーザーでは作業しない。作業用の IAM ユーザーに、以下のポリシーをインラインポリシーとして付ける。付ける操作だけは管理者（ほかに管理者の IAM ユーザーがいなければルートユーザー）で行う。作業が終わったら 7 節で外す。

`AdministratorAccess` や `IAMFullAccess` は付けない。付けると、作業用ユーザーが自分自身に管理者権限を付けられるようになる。このポリシーで作れるのは、GitHub 用の OIDC プロバイダとデプロイ用ロール、関数のロールの権限境界、`/lazy-home/*` の SSM パラメータだけ。

```json
{
  "Version": "2012-10-17",
  "Statement": [
    {
      "Sid": "BootstrapStack",
      "Effect": "Allow",
      "Action": [
        "cloudformation:CreateChangeSet",
        "cloudformation:DescribeChangeSet",
        "cloudformation:ExecuteChangeSet",
        "cloudformation:DeleteChangeSet",
        "cloudformation:DescribeStacks",
        "cloudformation:DescribeStackEvents",
        "cloudformation:DescribeStackResources",
        "cloudformation:GetTemplate"
      ],
      "Resource": "arn:aws:cloudformation:ap-northeast-1:<ACCOUNT_ID>:stack/lazy-home-bootstrap/*"
    },
    {
      "Sid": "FailedAppStackCleanup",
      "Effect": "Allow",
      "Action": [
        "cloudformation:DeleteStack",
        "cloudformation:DescribeStacks"
      ],
      "Resource": "arn:aws:cloudformation:ap-northeast-1:<ACCOUNT_ID>:stack/lazy-home/*"
    },
    {
      "Sid": "CloudFormationRead",
      "Effect": "Allow",
      "Action": [
        "cloudformation:GetTemplateSummary",
        "cloudformation:ValidateTemplate"
      ],
      "Resource": "*"
    },
    {
      "Sid": "GitHubOidcProvider",
      "Effect": "Allow",
      "Action": [
        "iam:CreateOpenIDConnectProvider",
        "iam:DeleteOpenIDConnectProvider",
        "iam:GetOpenIDConnectProvider",
        "iam:TagOpenIDConnectProvider",
        "iam:UntagOpenIDConnectProvider",
        "iam:UpdateOpenIDConnectProviderThumbprint",
        "iam:AddClientIDToOpenIDConnectProvider",
        "iam:RemoveClientIDFromOpenIDConnectProvider"
      ],
      "Resource": "arn:aws:iam::<ACCOUNT_ID>:oidc-provider/token.actions.githubusercontent.com"
    },
    {
      "Sid": "DeployRole",
      "Effect": "Allow",
      "Action": [
        "iam:CreateRole",
        "iam:DeleteRole",
        "iam:GetRole",
        "iam:UpdateRole",
        "iam:TagRole",
        "iam:UntagRole",
        "iam:PutRolePolicy",
        "iam:GetRolePolicy",
        "iam:DeleteRolePolicy",
        "iam:ListRolePolicies",
        "iam:ListAttachedRolePolicies"
      ],
      "Resource": "arn:aws:iam::<ACCOUNT_ID>:role/github-actions-lazy-home-deploy"
    },
    {
      "Sid": "WakeFunctionBoundary",
      "Effect": "Allow",
      "Action": [
        "iam:CreatePolicy",
        "iam:DeletePolicy",
        "iam:GetPolicy",
        "iam:GetPolicyVersion",
        "iam:ListPolicyVersions",
        "iam:ListEntitiesForPolicy",
        "iam:CreatePolicyVersion",
        "iam:DeletePolicyVersion",
        "iam:TagPolicy",
        "iam:UntagPolicy"
      ],
      "Resource": "arn:aws:iam::<ACCOUNT_ID>:policy/lazy-home-wake-function-boundary"
    },
    {
      "Sid": "LazyHomeParameters",
      "Effect": "Allow",
      "Action": [
        "ssm:PutParameter",
        "ssm:GetParameter",
        "ssm:AddTagsToResource"
      ],
      "Resource": "arn:aws:ssm:ap-northeast-1:<ACCOUNT_ID>:parameter/lazy-home/*"
    },
    {
      "Sid": "ConsoleListing",
      "Effect": "Allow",
      "Action": [
        "iam:ListOpenIDConnectProviders",
        "iam:ListRoles",
        "ssm:DescribeParameters"
      ],
      "Resource": "*"
    }
  ]
}
```

- SecureString は既定のキー（`aws/ssm`）で暗号化するので、KMS の権限は要らない。
- `ssm:GetParameter` は、あとで合言葉を AwakeSync に入れるときに値を確かめるためのもの。
- `iam:ListEntitiesForPolicy` は、CloudFormation が権限境界のポリシーを読み取る・更新する・削除する（失敗時のロールバックを含む）ときに使う。抜けていると、ロールバックで境界のポリシーを消せずスタックが `UPDATE_ROLLBACK_FAILED` になる。
- このポリシーは対象をデプロイ用ロール 1 つに絞っているが、それでも強い。ロールを作り（信頼ポリシーはこのとき決まる）、インラインポリシーを付けられるので、その気になれば自分が引き受けられるロールを作って権限を広げられる。CloudFormation は呼び出し元の権限でロールを作るため、これより弱くはできない。だから作業が終わったらすぐ 7 節で外す。
- 信頼ポリシーの更新（`iam:UpdateAssumeRolePolicy`）は初回の作成には要らないので入れていない。リポジトリ名やブランチを変えて 2 節を流し直すときだけ、一時的に足す。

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
  --capabilities CAPABILITY_NAMED_IAM
```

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

0 節で作業用の IAM ユーザーに付けたポリシーを外す。以降のデプロイは GitHub Actions がデプロイ用ロールで行うので、作業用ユーザーに権限を残しておく必要はない。準備用スタックを更新するとき（2 節）や SSM の値を変えるときだけ、また一時的に付ける。
