# ロールの権限の過不足の検証

テンプレートを変えたときに、それをデプロイするロールの権限が「足りない」「余っている」を、デプロイの前に見つけて直す仕組み。AWS には接続しない。

人が手で行う作業の手順書についても、書いてあるコマンドが、実行するロールの権限で足りるかを調べる（8 節）。

## 1. 使い方

```bash
make permcheck          # master から関係するファイルが変わっていれば、過不足を調べて直す
make permcheck-all      # 変わっていなくても調べて直す
make permcheck-runbook FILE=下書き.md   # リポジトリに入れない手順の下書きを調べる（8 節）
make permcheck-schemas  # リソーススキーマを AWS の公開サイトから取り直す
```

`go` があれば直接、無ければ開発用コンテナで動く。手順書だけが変わっていれば、手順書だけを調べ、ロールは直さない。先に `git fetch origin master` をしておく（master との分岐点のテンプレートと比べるため。分岐点が分からなければエラーで止まる）。

自動で動く場所は 3 つで、どれも同じコマンドを呼ぶ。

| 場所 | いつ | 過不足があると |
|---|---|---|
| pre-commit（`.githooks/pre-commit`） | 関係するファイルがコミットに含まれるとき | 直してからコミットを止める。差分を確かめ、`git add` してやり直す |
| CI の `permcheck` ジョブ | すべての PR（関係するファイルが変わっていなければ、検証せずに成功） | 失敗する |
| `permission-cleanup.yml` | `template.yaml` のデプロイの成功後と、`infra/bootstrap.yaml` のマージ後 | 権限を消す PR を作る（4 節） |

pre-commit は、git の設定 `core.hooksPath` が `.githooks` のときだけ動く。設定する方法は、コミットする場所で違う。

| 場所 | 設定する方法 |
|---|---|
| 手元の Claude | セッションの開始時に `.claude/settings.json` のフックが設定する（操作は要らない） |
| クラウドの Claude | クラウド環境の設定の「Setup script」に `git config --global core.hooksPath .githooks` を書く（環境ごとに一度だけ） |
| Claude を使わない | クローンごとに一度だけ `git config core.hooksPath .githooks` を実行する |

クラウドで別の方法が要るのは、プロジェクトのスレッドと、複数のリポジトリを付けたセッションでは、リポジトリの `.claude/settings.json` のフックと権限の設定（`--no-verify` の禁止も）が読まれないため。環境を作り直したら Setup script も書き直す。有効かどうかは `git config --get core.hooksPath` で確かめる（`.githooks` と出る）。

## 2. 何と何を比べるか

| テンプレート | デプロイするロール |
|---|---|
| `template.yaml` | `infra/bootstrap.yaml` の `DeployRole` |
| `infra/bootstrap.yaml` | `infra/iam-roles.yaml` の `OperatorRole` |
| `infra/iam-roles.yaml` | 比べない（ルートユーザーがデプロイする） |

要る権限は、次の 2 つを合わせたもの。

- テンプレートで使っているリソースの種類ごとの、CloudFormation のリソーススキーマの `handlers`（create / read / update / delete）の権限。スキーマは使う種類だけを `tools/permcheck/schemas/` に置く
- テンプレートからは分からない操作（デプロイのコマンド、手順書の手作業）。`tools/permcheck/config.yaml` の `operations` に、使う場所を理由にして書く

`infra/` にテンプレートを足したら、`config.yaml` の `checks` か `unchecked_templates` に書く。書かないとエラーになる。

## 3. 指摘の直し方

自動で直すのは、結果が 1 つに決まるものだけ。

| 自動で直す | 手で直す |
|---|---|
| 使わない操作・文を消す | `iam:*` / `sts:*` の操作を足す |
| ワイルドカードを、使う操作の列挙に置き換える | Deny や Condition が関わるもの |
| 足す先の文が 1 つに決まる操作を足す | Resource（ARN）の変更、足す先が決まらないもの |
| 使わなくなった種類の設定とスキーマを消す | |

スキーマの権限には、使っていない機能のためのものも多い。ロールに足す前に、本当に要るかを確かめ、要らなければ `config.yaml` の `exclusions` に理由と条件を書く。

| 条件 | 意味 |
|---|---|
| `unless_property` | そのプロパティを使っていない間だけ除外する。使い始めると「不足」として出る |
| `unless_changed` | そのプロパティが master から変わっていない間だけ除外する |
| `never` | どんなときも許可しない。ロールにあれば指摘する |
| 条件なし | どのプロパティにも対応しない操作。無くても動いた実績など、根拠を理由に書く |

反対に、スキーマに無いが実際には要る操作（タグの読み取りなど）は `extra` に書く。理由に **【推定】** や **【未確認】** とあるものは、根拠が弱いまま残している許可なので、要らないと分かったら消す。

## 4. リソースを消すとき

リソースを消すデプロイには、そのリソースを読み取る権限と消す権限が要る。先に権限を消すとデプロイが失敗するので、PR を 2 つに分ける。覚えておく必要はなく、2 つ目の PR は自動でできる。

1. リソースを消す PR。master にあって PR に無いリソースの権限は、まだ要るものとして数えるので「過剰」と出ない
2. デプロイの成功後（`infra/bootstrap.yaml` の分はマージ後）に、`permission-cleanup.yml` が権限を消す PR を作る。手順は PR の本文にある

名前を変えるなど、ARN が変わるときも同じ扱いになる。

2 つ目の PR が作られるには、リポジトリの設定「Allow GitHub Actions to create and approve pull requests」が要る（`docs/security-checks.md` 7 節）。

## 5. 新しい種類のリソースを足すとき

1. テンプレートに書き、`config.yaml` の `types` に ARN の作り方を足す
2. `make permcheck-schemas` でスキーマを取る
3. `make permcheck` を動かし、出た指摘を 3 節のとおりに直す（権限を足すか、理由を書いて除外する）
4. この検証の対象外のものも見直す: 監査用ロール `AuditRole`（ドリフト検出の読み取り）と `cmd/audit` の確認（`docs/security-checks.md` 5 節）、IAM の権限境界

## 6. ロールの変更を反映する順番

ロールのテンプレートは自動ではデプロイされない。

- 権限を**足す**ときは、ロールのデプロイが先、使う側のマージが後（`docs/deploy-setup.md` 0.1 節、2 節）
- 権限を**消す**ときは、使う側のデプロイが先（4 節）

## 7. 分からないこと（限界）

- スキーマの `handlers` は AWS が宣言したもので、実際に呼ばれる操作と違うことがある。「過不足なし」でも、デプロイが `AccessDenied` になることはある。足りなかった操作は、理由を書いて `extra` か `operations` に足す
- Lambda の関数のロールが実行中に使う権限、IAM の権限境界、Condition の中身の正しさは見ない（Condition 付きの許可は、条件を満たすものとして扱う）
- 対象の ARN が分からない操作が文にあると、その文の余分な Resource は指摘しない（使っているかもしれないため）
- pre-commit は飛ばす方法が残る（`git commit -an` のような書き方は `permissions.deny` に当たらない）。最後に止めるのは CI の `permcheck`
- ロールのテンプレートが、実際にデプロイ済みかは見ない
- スキーマは自動では新しくならない。3 か月に 1 回程度、`make permcheck-schemas` で取り直す

## 8. 手順書のコマンドの権限の検証

手順の途中で権限不足に気づき、権限を付け直してやり直すことをなくす。手順書の `aws` コマンドに要る操作を求め、実行するロール（`infra/iam-roles.yaml`）のポリシーと比べる。比べ方は 2 節と同じで、過剰は見ない。

### 8.1 いつ走るか

| 対象 | 走る場所 |
|---|---|
| 手順書（`docs/deploy-setup.md`、`docs/security-checks.md`） | `make permcheck`。pre-commit と CI で必ず走る（1 節） |
| ユーザーに出す案内・手順の下書き | Claude が `runbook` skill に従い、出す前に `make permcheck-runbook` を動かす |

下書きの検証は、Claude が skill と `CLAUDE.md` の決まりに従う前提で、機械的には強制できない。Claude Code のフックを使わないのは、クラウドのプロジェクトのスレッドでは、リポジトリの `.claude/settings.json` のフックが読まれないため（1 節）。

### 8.2 手順書の書き方

`aws` コマンドのあるコードブロックは、言語を `bash` にし、すぐ前に目印を書く。目印は表示されない。

| 書くもの | 目印 |
|---|---|
| 実行するロール | `<!-- permcheck: role=operator -->` |
| コマンドの出力などから決まる変数の値 | `<!-- permcheck: role=operator TOPIC_ARN=arn:{partition}:sns:{region}:{account}:lazy-home-alerts -->` |
| コンソールの操作（コードブロックは要らない） | `<!-- permcheck: role=operator actions=iam:ListRoles resources=* -->` |

- ロールは `operator`（作業用）、`audit`（監査用）、`viewer`（閲覧用）、`root`（ルートユーザー）。`root` は比べない。`viewer` は AWS 管理ポリシーの中身を読めないので、いつも未検証になる。
- 決まった値を 1 回だけ代入した変数は、目印が無くても値が分かる。ARN の一部だけが決まらないときは、ロールがどの値でも許可していれば足りているとみなす。
- 変数は引用符で囲む（`"$NAME"`）。囲まないと、別のオプションに分かれるかもしれないので未検証になる。

### 8.3 指摘の直し方

| 指摘 | 意味 | 直し方 |
|---|---|---|
| `[不足]` | ロールに許可が無い | 今の権限でできる手順に直す。できなければ `infra/iam-roles.yaml` に権限を足し、ロールの反映（`deploy-setup.md` 0.1 節、ルートユーザー）を手順の前提として先に書く |
| `[前提]` | 足りるが、その許可がまだ master に無い | 失敗にはしない。ロールの反映を先に行うよう、案内と PR の本文に書く |
| `[未検証]` | 足りているかを確かめられない | 8.4 節のとおり対応表に足す。目印の書き漏れなら足す。調べても分からなければ、直前の段落に `【権限は未検証】` と理由を書く |
| `[設定]` | 目印やコードブロックの書き間違い | 直す |

未検証のまま、足りていると書かない。`【権限は未検証】` は、すぐ後のコードブロック全体の未検証にかかる（ほかのコマンドと分けたいときは、ブロックを分ける）。失敗にはならないが、結果には出続ける。

### 8.4 コマンドと操作の対応表

`tools/permcheck/commands.yaml` に、コマンドごとの要る操作、対象の ARN、根拠を書く。コマンド名からの機械的な変換はしない（`apigatewayv2 get-api` に要るのは `apigateway:GET`、のような例外があるため）。

- 根拠は、AWS の Service Authorization Reference の「API operations」の表か、AWS CLI のソース・リファレンスで確かめて `source` に書く。推測では書かない。
- `options` には、付けても要る操作が増えないと確かめたオプションだけを書く。操作が増えるものは `option_grants` に書く。どちらにも無いオプションを使うと未検証になる（`--role-arn` は `iam:PassRole` が要る、など）。
- `aws cloudformation deploy` は、コマンド自体が呼ぶ操作に、テンプレートのリソースに要る操作（2 節）を足す。`config.yaml` の `checks` に無いテンプレートは未検証になる。
- `sam deploy` や `aws s3 sync` のように、内部で何を呼ぶかを調べていないものは書かない（未検証になる）。
- `aws` 以外のコマンドは、AWS を操作しないと分かっているものだけを `local_commands` に書く。`make audit` やスクリプトのように、中で AWS を呼ぶかもしれないものは書かない。
- 作業用ロールの操作を新しく使うときは、`config.yaml` の `operations` にも足す。足さないと、`make permcheck` がその権限を「過剰」として消す。

### 8.5 限界

- 文章だけで書いたコンソールの操作と、文中の `` `aws …` `` は見つけられない。コンソールの操作には、目印を必ず付ける。
- 条件（Condition）付きの許可は、条件を満たすかを見ないので未検証になる。
- 比べるのはリポジトリの `infra/iam-roles.yaml`。実際にデプロイ済みかは見ない（7 節）。
- `aws cloudformation delete-stack` で消えるリソースと、`continue-update-rollback` で戻すリソースに要る権限は調べない。
- 対応表の根拠（AWS の文書）が変わっても、自動では気づかない。
