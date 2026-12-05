"""CloudFormation テンプレートの読み込み、SAM の変換、組み込み関数の解決。"""

from __future__ import annotations

import copy
import json
import os
import re
from dataclasses import dataclass, field
from typing import Any

from cfnlint.decode import decode_str

SAM_TRANSFORM = "AWS::Serverless-2016-10-31"
# SAM の変換はコードの場所が S3 の URI であることを求める。権限の判定には関係しないので仮の値に置き換える。
_PLACEHOLDER_CODE_URI = "s3://permcheck-placeholder/code.zip"
_CODE_TYPES = {"AWS::Serverless::Function": "CodeUri", "AWS::Serverless::LayerVersion": "ContentUri"}

# 権限の判定に使う仮の値。アカウント ID は判定に影響しない（ポリシー側も同じ値で解決する）。
PSEUDO_ACCOUNT_ID = "123456789012"


class TemplateError(Exception):
    """テンプレートを読めない、または解決できない値があるとき。"""


def load_template(text: str, name: str) -> dict[str, Any]:
    """YAML / JSON のテンプレートを読む。短縮形（!Sub など）は Fn::Sub などの形になる。"""
    template, matches = decode_str(text)
    if matches or not isinstance(template, dict):
        detail = "; ".join(str(m) for m in matches) or "テンプレートの形ではありません"
        raise TemplateError(f"{name} を読めません: {detail}")
    return _plain(template)


def _plain(value: Any) -> Any:
    """cfn-lint の独自の型（dict_node など）を素の dict / list / str に直す。"""
    if isinstance(value, dict):
        return {str(k): _plain(v) for k, v in value.items()}
    if isinstance(value, list):
        return [_plain(v) for v in value]
    if isinstance(value, str):
        return str(value)
    return value


def has_sam_transform(template: dict[str, Any]) -> bool:
    transform = template.get("Transform")
    transforms = transform if isinstance(transform, list) else [transform]
    return SAM_TRANSFORM in transforms


def process(template: dict[str, Any], region: str) -> dict[str, Any]:
    """SAM の変換があれば、CloudFormation が実際に作るリソースの形に変換する（変換がなければそのまま返す）。"""
    if not has_sam_transform(template):
        return template
    # 変換は SAM CLI と同じ samtranslator を使う（tools/permcheck/requirements.txt で版を合わせている）。
    from samtranslator.translator.transform import transform

    source = copy.deepcopy(template)
    for resource in source.get("Resources", {}).values():
        key = _CODE_TYPES.get(resource.get("Type", ""))
        props = resource.get("Properties", {})
        if key and isinstance(props.get(key), str) and not props[key].startswith("s3://"):
            props[key] = _PLACEHOLDER_CODE_URI

    previous = os.environ.get("AWS_DEFAULT_REGION")
    os.environ["AWS_DEFAULT_REGION"] = region
    try:
        return _plain(transform(source, {}, _NoManagedPolicies()))
    except Exception as err:  # samtranslator は独自の例外を多く投げるので、まとめて扱う。
        raise TemplateError(f"SAM の変換に失敗しました: {err}") from err
    finally:
        if previous is None:
            os.environ.pop("AWS_DEFAULT_REGION", None)
        else:
            os.environ["AWS_DEFAULT_REGION"] = previous


class _NoManagedPolicies:
    """AWS 管理ポリシーの名前→ARN の対応表を AWS から取らない（認証情報を使わない）。

    Policies に管理ポリシーを名前で書くと変換に失敗する。ARN で書けば影響しない。
    """

    def load(self) -> dict[str, str]:
        return {}


_SUB_VAR = re.compile(r"\$\{([^}!][^}]*)\}")


@dataclass
class Resolver:
    """Ref / Fn::Sub / Fn::Join / Fn::GetAtt を、パラメータの既定値と仮の疑似パラメータで解決する。"""

    region: str
    stack_name: str
    parameters: dict[str, Any] = field(default_factory=dict)
    resources: dict[str, Any] = field(default_factory=dict)

    @classmethod
    def for_template(cls, template: dict[str, Any], region: str, stack_name: str) -> Resolver:
        params = {
            name: spec.get("Default")
            for name, spec in template.get("Parameters", {}).items()
            if spec.get("Default") is not None
        }
        return cls(region, stack_name, params, template.get("Resources", {}))

    def pseudo(self) -> dict[str, str]:
        return {
            "AWS::AccountId": PSEUDO_ACCOUNT_ID,
            "AWS::Region": self.region,
            "AWS::Partition": "aws",
            "AWS::URLSuffix": "amazonaws.com",
            "AWS::StackName": self.stack_name,
        }

    def resolve(self, value: Any) -> Any:
        """解決できない値は TemplateError にする（推測で埋めない）。"""
        if isinstance(value, list):
            return [self.resolve(v) for v in value]
        if not isinstance(value, dict):
            return value
        if len(value) != 1:
            return {k: self.resolve(v) for k, v in value.items()}
        (fn, arg), = value.items()
        if fn == "Ref":
            return self._ref(arg)
        if fn == "Fn::Sub":
            return self._sub(arg)
        if fn == "Fn::Join":
            sep, parts = arg
            return sep.join(str(self.resolve(p)) for p in self.resolve(parts))
        if fn == "Fn::GetAtt":
            return self._get_att(arg)
        if fn.startswith("Fn::"):
            raise TemplateError(f"{fn} は解決できません: {json.dumps(arg, ensure_ascii=False)}")
        return {fn: self.resolve(arg)}

    def _ref(self, name: str) -> str:
        pseudo = self.pseudo()
        if name in pseudo:
            return pseudo[name]
        if name in self.parameters:
            return str(self.parameters[name])
        resource = self.resources.get(name)
        if resource and resource.get("Type") == "AWS::IAM::ManagedPolicy":
            policy_name = resource.get("Properties", {}).get("ManagedPolicyName")
            if isinstance(policy_name, str):
                return f"arn:aws:iam::{PSEUDO_ACCOUNT_ID}:policy/{policy_name}"
        raise TemplateError(f"Ref {name} は解決できません")

    def _sub(self, arg: Any) -> str:
        text, local = (arg, {}) if isinstance(arg, str) else (arg[0], arg[1])

        def replace(match: re.Match[str]) -> str:
            name = match.group(1)
            if name in local:
                return str(self.resolve(local[name]))
            if "." in name:
                return str(self._get_att(name.split(".", 1)))
            return self._ref(name)

        # ${!Literal} は ${Literal} という文字列のまま残る。
        return _SUB_VAR.sub(replace, text).replace("${!", "${")

    def _get_att(self, arg: Any) -> str:
        logical_id, attr = arg if isinstance(arg, list) else arg.split(".", 1)
        resource = self.resources.get(logical_id, {})
        role_name = resource.get("Properties", {}).get("RoleName")
        if resource.get("Type") == "AWS::IAM::Role" and attr == "Arn" and isinstance(role_name, str):
            return f"arn:aws:iam::{PSEUDO_ACCOUNT_ID}:role/{role_name}"
        raise TemplateError(f"Fn::GetAtt {logical_id}.{attr} は解決できません")
