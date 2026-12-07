# lazy-home

[![MIT License](http://img.shields.io/badge/license-MIT-blue.svg?style=flat)](https://github.com/snoozers/lazy-home/blob/master/LICENSE)

<img src="./static/public/images/lazy-home.png" width="100%">

## status
旧システム（Python / AWS SAM）は撤去しました。要件を定義し直して Go で作り直す予定です。旧システムのコードはコミット `7d88ca2` 以前の履歴にあります。

## security
セキュリティチェックは週 1 回自動で動き、問題があれば非公開の snoozers/external-brain に `security` ラベルの Issue で知らせます。領域ごとの仕組みと対応の手順は [docs/security-checks.md](./docs/security-checks.md) を参照してください。

## introduction
- [Qiita 【夢】スマートホーム化を始めた 〜寝起き編〜](https://qiita.com/snoozers/items/2082c6803a03e8c7c948)（旧システムの紹介記事）

## Third-party notices
- `.claude/rules/` 配下の規約ファイルは [ECC](https://github.com/affaan-m/ECC)（Copyright (c) 2026 Affaan Mustafa）から複製したもので、MIT License の下で利用しています。ライセンス全文は [.claude/rules/LICENSE](./.claude/rules/LICENSE) を参照してください。
- 開発には [claude-code-harness](https://github.com/Chachamaru127/claude-code-harness)（MIT License, Copyright (c) 2024-2025 Manus AI & Chachamaru）を Claude Code プラグインとして利用しています。リポジトリにはそのコードを含んでいません。
