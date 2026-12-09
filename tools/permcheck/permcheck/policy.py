"""検証するロールの IAM ポリシーを読み、操作とリソースの一致を判定する。"""

from __future__ import annotations

from dataclasses import dataclass
from fnmatch import fnmatchcase
from typing import Any

from .templates import Resolver, TemplateError


@dataclass(frozen=True)
class Statement:
    sid: str
    effect: str
    actions: tuple[str, ...]  # 小文字。ワイルドカードを含みうる
    resources: tuple[str, ...]
    conditional: bool

    def matches_action(self, action: str) -> bool:
        return any(fnmatchcase(action.lower(), pattern) for pattern in self.actions)

    def matches_resource(self, arn: str) -> bool:
        return any(arn_matches(arn, pattern) for pattern in self.resources)


def arn_matches(arn: str, pattern: str) -> bool:
    """ポリシーの Resource（* と ? を使える）が ARN に当てはまるか。

    ARN 側の * はテンプレートでは決まらない部分（CloudFormation が付ける名前の末尾など）で、
    ポリシー側の * でだけ当てはまる。
    """
    return fnmatchcase(arn, pattern)


def _as_list(value: Any) -> list[Any]:
    return value if isinstance(value, list) else [value]


def role_statements(template: dict[str, Any], logical_id: str, resolver: Resolver) -> list[Statement]:
    """AWS::IAM::Role のインラインポリシーの文を返す。判定できない書き方はエラーにする（見落とさないため）。"""
    resource = template.get("Resources", {}).get(logical_id)
    if not resource or resource.get("Type") != "AWS::IAM::Role":
        raise TemplateError(f"{logical_id} は AWS::IAM::Role ではありません")
    props = resource.get("Properties", {})
    if props.get("ManagedPolicyArns"):
        raise TemplateError(f"{logical_id}: ManagedPolicyArns の権限は判定できません。インラインポリシーに書いてください")

    statements: list[Statement] = []
    for policy in props.get("Policies", []):
        for index, raw in enumerate(_as_list(policy["PolicyDocument"].get("Statement", []))):
            sid = raw.get("Sid") or f"{policy.get('PolicyName')}[{index}]"
            for unsupported in ("NotAction", "NotResource", "NotPrincipal"):
                if unsupported in raw:
                    raise TemplateError(f"{logical_id} の {sid}: {unsupported} は判定できません")
            statements.append(
                Statement(
                    sid=sid,
                    effect=raw["Effect"],
                    actions=tuple(str(a).lower() for a in _as_list(resolver.resolve(raw["Action"]))),
                    resources=tuple(str(r) for r in _as_list(resolver.resolve(raw["Resource"]))),
                    conditional=bool(raw.get("Condition")),
                )
            )
    return statements
