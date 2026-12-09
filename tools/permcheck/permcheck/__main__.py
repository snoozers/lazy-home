"""デプロイに使うロールの権限の過不足を検証する。使い方は docs/deploy-permissions.md。

  python -m permcheck check [--config infra/deploy-permissions.yaml] [--base-ref REF] [--root DIR]
  python -m permcheck deployed --repo infra/bootstrap.yaml --deployed DEPLOYED.yaml
"""

from __future__ import annotations

import argparse
import subprocess
import sys
from pathlib import Path

from .check import Report, StackInput, evaluate
from .config import CheckSpec, Config, ConfigError, parse_config
from .policy import role_statements
from .schemas import SchemaError
from .templates import Resolver, TemplateError, load_template, process

EXIT_OK, EXIT_FAILED, EXIT_ERROR = 0, 1, 2


def _git_show(root: Path, ref: str, path: str) -> str | None:
    """REF の時点のファイルの中身。そのときファイルが無ければ None。"""
    result = subprocess.run(
        ["git", "-C", str(root), "show", f"{ref}:{path}"], capture_output=True, text=True, check=False
    )
    if result.returncode == 0:
        return result.stdout
    exists = subprocess.run(
        ["git", "-C", str(root), "rev-parse", "--verify", "--quiet", f"{ref}^{{commit}}"],
        capture_output=True, check=False,
    )
    if exists.returncode != 0:
        raise TemplateError(f"{ref} が見つかりません（git fetch してください）")
    return None


def _stack_inputs(spec: CheckSpec, config: Config, root: Path, base_ref: str | None) -> list[StackInput]:
    inputs = []
    for stack in spec.stacks:
        current = process(load_template((root / stack.template).read_text(encoding="utf-8"), stack.template), config.region)
        previous = None
        if base_ref:
            text = _git_show(root, base_ref, stack.template)
            previous = process(load_template(text, f"{base_ref}:{stack.template}"), config.region) if text else {}
        inputs.append(StackInput(stack.name, current, previous))
    return inputs


def _print_report(spec: CheckSpec, report: Report) -> None:
    role = f"{spec.role_template} の {spec.role_resource}"
    print(f"== {spec.name}: {role}")
    sections = (
        ("不足（デプロイが権限エラーで失敗します）", report.missing),
        ("過剰（デプロイに使わない権限です）", report.excess),
        ("設定の誤り（infra/deploy-permissions.yaml）", report.config),
        ("補足", report.notes),
    )
    for title, items in sections:
        if items:
            print(f"-- {title}: {len(items)} 件")
            for item in items:
                print(f"  - {item}")
    print("OK: 過不足はありません" if report.ok else "NG: 上の項目を直してください（手順は docs/deploy-permissions.md）")


def run_check(args: argparse.Namespace) -> int:
    root = Path(args.root)
    config = parse_config((root / args.config).read_text(encoding="utf-8"))
    ok = True
    for spec in config.checks:
        if args.only and spec.name not in args.only:
            continue
        role_template = load_template((root / spec.role_template).read_text(encoding="utf-8"), spec.role_template)
        resolver = Resolver.for_template(role_template, config.region, spec.role_stack)
        statements = role_statements(role_template, spec.role_resource, resolver)
        report = evaluate(spec, config.region, statements, _stack_inputs(spec, config, root, args.base_ref))
        _print_report(spec, report)
        ok = ok and report.ok
    return EXIT_OK if ok else EXIT_FAILED


def run_deployed(args: argparse.Namespace) -> int:
    """デプロイ済みのテンプレートがリポジトリのものと同じか（コメントと書式の違いは無視する）。"""
    repo = load_template(Path(args.repo).read_text(encoding="utf-8"), args.repo)
    deployed = load_template(Path(args.deployed).read_text(encoding="utf-8"), "デプロイ済みのテンプレート")
    if repo == deployed:
        print(f"OK: {args.repo} はデプロイ済みです")
        return EXIT_OK
    changed = sorted(
        name
        for name in set(repo.get("Resources", {})) | set(deployed.get("Resources", {}))
        if repo.get("Resources", {}).get(name) != deployed.get("Resources", {}).get(name)
    )
    detail = f"（違うリソース: {', '.join(changed)}）" if changed else ""
    print(f"NG: {args.repo} の変更がまだデプロイされていません{detail}。先に手動でデプロイしてください（docs/deploy-setup.md）")
    return EXIT_FAILED


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(prog="permcheck", description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    sub = parser.add_subparsers(dest="command", required=True)
    check = sub.add_parser("check", help="ロールの権限の過不足を検証する")
    check.add_argument("--config", default="infra/deploy-permissions.yaml")
    check.add_argument("--root", default=".", help="リポジトリのルート")
    check.add_argument("--base-ref", help="比べる前のコミット（PR の場合は master）。外したリソースの削除の権限を数える")
    check.add_argument("--only", action="append", help="この名前の検証だけを行う（繰り返し指定できる）")
    check.set_defaults(func=run_check)
    deployed = sub.add_parser("deployed", help="デプロイ済みのテンプレートがリポジトリのものと同じか確かめる")
    deployed.add_argument("--repo", required=True)
    deployed.add_argument("--deployed", required=True)
    deployed.set_defaults(func=run_deployed)

    args = parser.parse_args(argv)
    try:
        return args.func(args)
    except (ConfigError, TemplateError, SchemaError, OSError) as err:
        print(f"エラー: {err}", file=sys.stderr)
        return EXIT_ERROR


if __name__ == "__main__":
    sys.exit(main())
