"""CloudFormation のリソーススキーマ（handlers の permissions）と IAM の操作の一覧。

どちらも cfn-lint に同梱されているもの（AWS が公開しているスキーマと、サービス認可リファレンスの写し）を使う。
cfn-lint の版は tools/permcheck/requirements.txt で固定しているので、結果は版を上げるまで変わらない。
"""

from __future__ import annotations

import json
from functools import cache
from importlib import resources
from typing import Any

# スタックの作成・更新・削除とロールバックで CloudFormation が呼ぶハンドラー。list は使わない（一覧の取得用）。
STACK_OPERATIONS = ("create", "read", "update", "delete")
# リソースを消すとき（テンプレートから外したとき）に呼ぶハンドラー。
REMOVAL_OPERATIONS = ("read", "delete")


class SchemaError(Exception):
    """リソースの種類のスキーマが無い、またはハンドラーの権限が書かれていないとき。"""


def _data_dir() -> Any:
    return resources.files("cfnlint") / "data"


@cache
def _provider_index(region: str) -> dict[str, str]:
    path = _data_dir() / "schemas" / "providers" / f"{region}.json"
    return json.loads(path.read_text(encoding="utf-8"))


@cache
def _schema(region: str, type_name: str) -> dict[str, Any]:
    key = _provider_index(region).get(type_name)
    if key is None:
        raise SchemaError(f"{type_name} のスキーマが {region} にありません（cfn-lint の版を確かめてください）")
    path = _data_dir() / "schemas" / "resources" / f"{key}.json"
    return json.loads(path.read_text(encoding="utf-8"))


def handler_permissions(region: str, type_name: str, operations: tuple[str, ...]) -> dict[str, set[str]]:
    """操作（小文字）→ その操作を要するハンドラー名の集合。"""
    handlers = _schema(region, type_name).get("handlers")
    if not handlers:
        raise SchemaError(f"{type_name} のスキーマに handlers がありません（必要な権限を判定できません）")
    result: dict[str, set[str]] = {}
    for op in operations:
        for action in handlers.get(op, {}).get("permissions", []):
            result.setdefault(action.lower(), set()).add(op)
    return result


@cache
def _catalog() -> dict[str, Any]:
    path = _data_dir() / "AdditionalSpecs" / "Policies.json"
    return json.loads(path.read_text(encoding="utf-8"))


def service_actions(service: str) -> set[str] | None:
    """サービスの IAM の操作（小文字、"service:action" の形）。一覧に無いサービスは None。"""
    entry = _catalog().get(service.lower())
    if entry is None:
        return None
    return {f"{service.lower()}:{name}" for name in entry.get("Actions", {})}


def supports_resource_level(action: str) -> bool | None:
    """操作がリソースの ARN で絞れるか。一覧に無い操作は None（判定しない）。"""
    service, _, name = action.lower().partition(":")
    entry = _catalog().get(service, {}).get("Actions", {}).get(name)
    if entry is None:
        return None
    return bool(entry.get("Resources"))
