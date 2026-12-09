"""設定ファイル（infra/deploy-permissions.yaml）の読み込み。書式はそのファイルの先頭のコメントを参照。"""

from __future__ import annotations

from dataclasses import dataclass, field
from typing import Any

import yaml


class ConfigError(Exception):
    """設定ファイルの書式の誤り。"""


@dataclass(frozen=True)
class StackSpec:
    name: str  # スタック名（CloudFormation が付ける名前の判定に使う）
    template: str  # リポジトリのルートからのパス


@dataclass(frozen=True)
class ArnRule:
    service: str  # この ARN で絞る操作のサービス名（IAM の接頭辞）
    arns: tuple[str, ...]  # {partition} {region} {account} {name} を置き換える。どれか 1 つに当てはまれば足りる
    name_property: str | None = None  # 名前を表すプロパティ。無ければ CloudFormation が付ける名前（スタック名-論理ID-*）


@dataclass(frozen=True)
class Exclusion:
    type: str
    actions: frozenset[str]
    reason: str
    unless_property: tuple[str, ...] = ()  # このプロパティを使うリソースがあれば必要になる
    unless_changed: tuple[str, ...] = ()  # 前のテンプレートからこのプロパティが変わったら必要になる
    never: bool = False  # 必要でも与えない（与えていたらエラー）


@dataclass(frozen=True)
class Grant:
    actions: frozenset[str]
    reason: str


@dataclass(frozen=True)
class CheckSpec:
    name: str
    role_template: str
    role_resource: str
    role_stack: str
    stacks: tuple[StackSpec, ...]
    arns: dict[str, ArnRule] = field(default_factory=dict)
    tooling: tuple[Grant, ...] = ()
    exclusions: tuple[Exclusion, ...] = ()
    broad_resources: tuple[Grant, ...] = ()


@dataclass(frozen=True)
class Config:
    region: str
    checks: tuple[CheckSpec, ...]


def _reason(entry: dict[str, Any], where: str) -> str:
    reason = str(entry.get("reason", "")).strip()
    if not reason:
        raise ConfigError(f"{where}: reason（理由）を書いてください")
    return reason


def _actions(entry: dict[str, Any], where: str) -> frozenset[str]:
    actions = entry.get("actions")
    if not actions or not isinstance(actions, list):
        raise ConfigError(f"{where}: actions を一覧で書いてください")
    return frozenset(str(a).lower() for a in actions)


def _grants(raw: list[dict[str, Any]], where: str) -> tuple[Grant, ...]:
    return tuple(
        Grant(_actions(e, f"{where}[{i}]"), _reason(e, f"{where}[{i}]")) for i, e in enumerate(raw or [])
    )


def _exclusion(entry: dict[str, Any], where: str) -> Exclusion:
    exclusion = Exclusion(
        type=str(entry.get("type", "")),
        actions=_actions(entry, where),
        reason=_reason(entry, where),
        unless_property=tuple(entry.get("unless_property", [])),
        unless_changed=tuple(entry.get("unless_changed", [])),
        never=bool(entry.get("never", False)),
    )
    if not exclusion.type.startswith("AWS::"):
        raise ConfigError(f"{where}: type にリソースの種類（AWS::...）を書いてください")
    conditions = [bool(exclusion.unless_property), bool(exclusion.unless_changed), exclusion.never]
    if sum(conditions) > 1:
        raise ConfigError(f"{where}: unless_property / unless_changed / never はどれか 1 つだけ書いてください")
    return exclusion


def _check(raw: dict[str, Any]) -> CheckSpec:
    name = str(raw.get("name", ""))
    where = f"checks.{name or '?'}"
    role = raw.get("role", {})
    stacks = tuple(
        StackSpec(name=str(s.get("name", "")), template=str(s.get("template", ""))) for s in raw.get("stacks", [])
    )
    if not name or not role.get("template") or not role.get("resource") or not stacks:
        raise ConfigError(f"{where}: name / role.template / role.resource / stacks は必須です")
    for stack in stacks:
        if not stack.name or not stack.template:
            raise ConfigError(f"{where}: stacks の各要素には name と template を書いてください")
    arns = {
        type_name: ArnRule(str(rule["service"]), tuple(rule["arns"]), rule.get("name_property"))
        for type_name, rule in (raw.get("arns") or {}).items()
    }
    return CheckSpec(
        name=name,
        role_template=str(role["template"]),
        role_resource=str(role["resource"]),
        role_stack=str(role.get("stack", "role-stack")),
        stacks=stacks,
        arns=arns,
        tooling=_grants(raw.get("tooling", []), f"{where}.tooling"),
        exclusions=tuple(_exclusion(e, f"{where}.exclusions[{i}]") for i, e in enumerate(raw.get("exclusions", []))),
        broad_resources=_grants(raw.get("broad_resources", []), f"{where}.broad_resources"),
    )


def parse_config(text: str) -> Config:
    raw = yaml.safe_load(text) or {}
    region = raw.get("region")
    if not region or not raw.get("checks"):
        raise ConfigError("region と checks は必須です")
    return Config(region=str(region), checks=tuple(_check(c) for c in raw["checks"]))
