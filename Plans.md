# Plans

## 進行中

- [ ] 旧システム（Python / AWS SAM）の撤去 `cc:WIP`
  - [x] リポジトリからコード・SAM テンプレート・デプロイワークフロー・旧構成図を削除
  - [ ] AWS の CloudFormation スタック `lazy-home` を削除（`sam delete`。Lambda / API Gateway / Step Functions / IoT Events / IAM ロール / ロググループがまとめて消える）
  - [ ] S3 のビルド成果物バケット（`lazy-home-build-source` と `S3_ARTIFACT_BUCKET_NAME`）を削除
  - [ ] GitHub リポジトリの Actions シークレット（AWS キー、LINE / SwitchBot / Sesame / Twitter のトークン）を削除し、デプロイ用 IAM ユーザーのアクセスキーを無効化
  - [ ] 外部サービスの後片付け: SwitchBot の Webhook 登録解除、IFTTT アプレット、LINE の Webhook URL、X（Twitter）アプリ

## TODO

- [ ] 要件の再定義（寝起き業務・施錠業務）。利用コストも含めて設計する `cc:TODO`
- [ ] Go での再実装方針を決める（ランタイム、デプロイ方法、テスト方針） `cc:TODO`

## 完了

<!-- 例: - [x] タスク名 `cc:完了` -->
