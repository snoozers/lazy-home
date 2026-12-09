# デプロイ用ロールの権限の過不足を、デプロイの前に確かめる

アプリのスタック（`template.yaml`）は、GitHub Actions がデプロイ用ロール `github-actions-lazy-home-deploy`（`infra/bootstrap.yaml` の `DeployRole`）でデプロイする。ロールの権限が足りないと、CloudFormation がリソースの作成とロールバックを終えるまで待ってから失敗する。逆に権限が多すぎると、ロールを乗っ取られたときの被害が大きくなる。

そこで、リソースを変える PR の段階で、ロールの権限が「不足なし・過剰なし」かを `tools/permcheck` で確かめる。

## 仕組み

| いつ | 何を確かめるか | どこで |
|---|---|---|
| PR と master への push | `template.yaml` のデプロイに要る権限と、`infra/bootstrap.yaml` の `DeployRole` の権限が一致するか | `ci.yml` の `deploy-permissions` |
| デプロイの直前 | 準備用スタック（`lazy-home-bootstrap`）がリポジトリの `infra/bootstrap.yaml` のとおりにデプロイ済みか | `deploy.yml` の `Check that the bootstrap stack is deployed` |

どちらも数十秒で終わり、CloudFormation のスタックの操作を始める前に止まる。

### 必要な権限の求め方

```
必要な権限 = スタックの各リソースの種類のハンドラー（create / read / update / delete）の権限
           + テンプレートから外したリソースの read / delete の権限（PR の向き先と比べる）
           + tooling（sam deploy や CloudFormation 自身が呼ぶ権限）
           - exclusions（使っていないプロパティのための権限など）
```

- SAM の変換（`AWS::Serverless::*` → 実際のリソース）は、SAM CLI と同じ `samtranslator` で手元で行う。版は `deploy.yml` の SAM CLI（1.174.1）に合わせている。
- ハンドラーの権限は、AWS が公開している CloudFormation のリソーススキーマ（`handlers.<操作>.permissions`）を使う。cfn-lint に同梱されたものを読むので、AWS の認証情報もネットワークも使わない。
- スキーマの権限は「どのプロパティを使っても足りる」上限で、使っていないプロパティ（VPC、KMS など）のための権限も含む。そのまま与えると過剰になるので、`infra/deploy-permissions.yaml` の `exclusions` に理由付きで除く。
  - `unless_property`: そのプロパティを使うリソースが現れたら、除外が自動で外れて「不足」になる（例: 関数に `VpcConfig` を足すと `ec2:Describe*` が要ると出る）。
  - `unless_changed`: そのプロパティが変わる PR でだけ必要になる（例: 関数のロールの信頼ポリシー）。
  - `never`: 要っても与えない（例: 関数のロールから権限境界を外す操作）。
- 名前が決まっているリソース（ロググループ、関数、トピック、アラーム、ロール）は ARN も作り、その ARN に許可があるかを確かめる。名前を変えたのにポリシーを直し忘れると「不足」になる。
- 「過剰」は次のもの:
  - どのリソースにも tooling にも使われない操作
  - 不要な操作まで含むワイルドカード（`lambda:*` など。IAM の操作の一覧で展開して判定する）
  - どのリソースにも当てはまらない Resource の ARN
  - ARN で絞れる操作を `Resource: "*"` で与えているもの（理由があれば `broad_resources` に書く）
  - `never` の操作

## リソースを変えるときの流れ

1. `template.yaml` を直して PR を出す。CI の `deploy-permissions` が不足・過剰を出す。手元で動かすなら:

   ```bash
   python3 -m venv /tmp/permcheck && /tmp/permcheck/bin/pip install --require-hashes --no-deps -r tools/permcheck/requirements.txt
   PYTHONPATH=tools/permcheck /tmp/permcheck/bin/python -m permcheck check --base-ref origin/master
   ```

2. 出た項目を直す。
   - 不足: `infra/bootstrap.yaml` の `DeployRole` に、出た操作とリソースを足す。使わないプロパティのための権限なら、足さずに `exclusions` に理由付きで書く。
   - 過剰: `DeployRole` から消す。消せない理由があれば、`tooling` / `broad_resources` に理由付きで書く。
   - 設定の誤り: 使われなくなった除外などを消す。
3. 権限を**足す** PR は、マージの前に、作業用ロールで準備用スタックを PR のブランチからデプロイする（`docs/deploy-setup.md` の 2 節）。忘れても、`deploy.yml` のデプロイ前の確認で止まる。
4. リソースを**外す** PR は、外したリソースの削除に今の権限が要るので、権限はそのまま残してマージする（CI は向き先と比べて、削除の権限を必要なものとして数える）。デプロイが終わると、次の CI で残した権限が「過剰」と出るので、別の PR で `DeployRole` から消し、準備用スタックをデプロイしてからマージする。

## 限界

- スキーマの権限は AWS の自己申告で、実際の呼び出しと違うことがある。分かった例は `tooling` に根拠付きで書いている（例: スタックのタグの付け外しで呼ばれる `iam:ListRoleTags`）。
- `Condition` 付きの許可は「許可あり」として扱う（条件が満たされるかは見ない）。条件の付かない `Deny` だけを拒否として扱う。
- ARN を確かめるのは、`arns` に書いた種類のリソースと、そのサービスの操作だけ。ほかは操作の有無だけを見る。
- 推定に頼っている項目（`sns:ListTopics` と `cloudwatch:DescribeAlarms` の `"*"`）は、`infra/deploy-permissions.yaml` の理由に「推定」と書いている。確かめられたら外す。

## 依存の更新

`tools/permcheck/requirements.txt` はハッシュ付きで固定している。`requirements.in` を直したら作り直す:

```bash
pip install pip-tools && cd tools/permcheck && pip-compile --generate-hashes --strip-extras -o requirements.txt requirements.in
```

cfn-lint を上げるとリソーススキーマも新しくなり、AWS がハンドラーの権限を変えていれば CI に出る。`aws-sam-translator` は SAM CLI を上げるときに、その SAM CLI が使う版に合わせて手で上げる（Dependabot の対象から外している）。
