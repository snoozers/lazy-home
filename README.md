# lazy-home

[![MIT License](http://img.shields.io/badge/license-MIT-blue.svg?style=flat)](https://github.com/snoozers/lazy-home/blob/master/LICENSE)

<img src="./static/public/images/lazy-home.png" width="100%">

## status
自宅のスマートホーム自動化を Go（AWS Lambda）で動かしています。

| 機能 | 状況 |
|---|---|
| 起床: AwakeSync（Apple Watch）に起こされる前に、SwitchBot でカーテンを開ける | 稼働中 |
| 起床前のエアコン: 就寝時に iPhone から起床時刻を受け取り、起こされうる時刻より前に、季節と室温・湿度に応じて冷房・暖房をつける | 実装済み（設定待ち） |
| 攻撃の検知: 起床 API へのリクエストの急増を検知して LINE とメールに通知し、閾値を超えたら自動で止める | 稼働中 |
| 定期セキュリティチェック: 依存・コード・IaC・AWS アカウントの設定を週 1 回確かめる | 稼働中 |
| 玄関の施錠・解錠（SESAME）、外出時の家電オフ | 未着手 |

要件と仕様は [docs/requirements.md](./docs/requirements.md) にまとめています。

## architecture
```
iPhone（就寝時）──POST /schedule──▶ API Gateway (HTTP API) ──▶ Lambda lazy-home-schedule ──▶ EventBridge Scheduler（次の朝の予約 1 つ）
                                                                       起床の少し前 ──▶ Lambda lazy-home-aircon ──▶ SwitchBot API v1.1（室温・湿度 → エアコン）
AwakeSync ──POST /wake──▶ API Gateway (HTTP API) ──▶ Lambda lazy-home-wake ──▶ SwitchBot API v1.1（カーテンを開けるシーン）
                                │                          └─ 失敗したら LINE に通知
                                ▼
                     CloudWatch アラーム ──▶ SNS lazy-home-alerts ──▶ Lambda lazy-home-guard（LINE に転送・自動停止）
```

- 秘密（合言葉、SwitchBot・LINE のトークン）は SSM Parameter Store に置き、リポジトリと CI には置きません。
- リソースはすべて `template.yaml`（AWS SAM）で定義し、リージョンは ap-northeast-1 です。

## layout
| パス | 中身 |
|---|---|
| `cmd/wake` | 起床 API の Lambda |
| `cmd/schedule` | 起床時刻の受付（`POST /schedule`）の Lambda。エアコンの予約を Scheduler に置く |
| `cmd/aircon` | 起床前のエアコンの Lambda（Scheduler から呼ばれる） |
| `cmd/guard` | 攻撃を検知したときの通知・停止用 Lambda |
| `cmd/audit` | AWS アカウントの設定を読み取りだけで確かめる監査プログラム（Lambda ではない） |
| `internal/` | 設定の読み込み（SSM）、SwitchBot・LINE のクライアント、エアコンの予約（Scheduler） |
| `template.yaml` | アプリのリソース（SAM） |
| `infra/` | デプロイ用ロールと作業用ロールのテンプレート（手動でデプロイ） |
| `docs/` | 要件定義、デプロイの準備、セキュリティチェック |

## development
Go のコマンドは開発用コンテナ（`compose.yaml`）の中で動かすので、手元に Go は要りません。Docker だけ用意してください。

```bash
make test   # テスト（レースディテクタとカバレッジ付き）
make lint   # go vet と golangci-lint
make fmt    # 整形
make shell  # 開発用コンテナのシェル
make audit  # AWS の設定チェックを詳細付きで実行（先に aws login）
```

## deploy
master に push すると、Go やテンプレートが変わったときだけ GitHub Actions（`.github/workflows/deploy.yml`）が OIDC で AWS にデプロイします。AWS 側で一度だけ行う準備と、自動停止からの戻し方は [docs/deploy-setup.md](./docs/deploy-setup.md) を参照してください。

## security
セキュリティチェックは週 1 回自動で動き、問題があれば `security` ラベルの Issue で知らせます。領域ごとの仕組みと対応の手順は [docs/security-checks.md](./docs/security-checks.md) を参照してください。

## Third-party notices
- `.claude/rules/` 配下の規約ファイルは [ECC](https://github.com/affaan-m/ECC)（Copyright (c) 2026 Affaan Mustafa）から複製したもので、MIT License の下で利用しています。ライセンス全文は [.claude/rules/LICENSE](./.claude/rules/LICENSE) を参照してください。
- 開発には [claude-code-harness](https://github.com/Chachamaru127/claude-code-harness)（MIT License, Copyright (c) 2024-2025 Manus AI & Chachamaru）を Claude Code プラグインとして利用しています。リポジトリにはそのコードを含んでいません。
