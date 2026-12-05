"""ロールの権限が、スタックのデプロイに必要な権限と過不足なく一致するかを判定する。

必要な権限 = スタックの各リソースの種類のハンドラー（create / read / update / delete）の権限
           + テンプレートから外したリソースの read / delete の権限
           + デプロイの道具（sam deploy や CloudFormation 自身）が使う権限（設定の tooling）
           - 設定の exclusions（使っていないプロパティのための権限など。理由付き）
"""

from __future__ import annotations

from dataclasses import dataclass, field
from typing import Any

from .config import ArnRule, CheckSpec, Exclusion
from .policy import Statement, arn_matches
from .schemas import REMOVAL_OPERATIONS, STACK_OPERATIONS, handler_permissions, service_actions, supports_resource_level
from .templates import PSEUDO_ACCOUNT_ID, Resolver, TemplateError

_EXAMPLES = 5


@dataclass(frozen=True)
class StackInput:
    name: str
    current: dict[str, Any]
    previous: dict[str, Any] | None  # 比べる前のテンプレート（PR の場合は master のもの）。無ければ None


@dataclass(frozen=True)
class Requirement:
    action: str
    arns: tuple[str, ...] | None  # None はリソースを判定しない（操作だけを確かめる）
    source: str


@dataclass
class Report:
    missing: list[str] = field(default_factory=list)
    excess: list[str] = field(default_factory=list)
    config: list[str] = field(default_factory=list)
    notes: list[str] = field(default_factory=list)

    @property
    def ok(self) -> bool:
        return not (self.missing or self.excess or self.config)


def _get_path(props: dict[str, Any], path: str) -> Any:
    value: Any = props
    for key in path.split("."):
        if not isinstance(value, dict) or key not in value:
            return None
        value = value[key]
    return value


def _resources(template: dict[str, Any] | None) -> dict[str, dict[str, Any]]:
    return (template or {}).get("Resources", {})


class _Collector:
    def __init__(self, spec: CheckSpec, region: str, report: Report) -> None:
        self.spec = spec
        self.region = region
        self.report = report
        self.requirements: list[Requirement] = []
        self.forbidden: dict[str, str] = {}
        self.present_types: set[str] = set()

    def collect(self, stacks: list[StackInput]) -> None:
        for stack in stacks:
            self._stack(stack)
        for grant in self.spec.tooling:
            for action in sorted(grant.actions):
                self.requirements.append(Requirement(action, None, f"デプロイの道具（{grant.reason}）"))
        self._validate_exclusions()

    def _stack(self, stack: StackInput) -> None:
        current = _resources(stack.current)
        previous = _resources(stack.previous)
        resolver = Resolver.for_template(stack.current, self.region, stack.name)
        for logical_id, resource in current.items():
            self.present_types.add(resource["Type"])
            self._resource(stack, resolver, logical_id, resource, STACK_OPERATIONS, current)
        for logical_id, resource in previous.items():
            if current.get(logical_id, {}).get("Type") == resource["Type"]:
                continue
            self.present_types.add(resource["Type"])
            old_resolver = Resolver.for_template(stack.previous or {}, self.region, stack.name)
            self._resource(stack, old_resolver, logical_id, resource, REMOVAL_OPERATIONS, previous, removed=True)

    def _resource(
        self,
        stack: StackInput,
        resolver: Resolver,
        logical_id: str,
        resource: dict[str, Any],
        operations: tuple[str, ...],
        siblings: dict[str, dict[str, Any]],
        removed: bool = False,
    ) -> None:
        type_name = resource["Type"]
        label = f"{stack.name}/{logical_id}（{type_name}{'、削除' if removed else ''}）"
        arns = self._arns(stack.name, resolver, logical_id, resource)
        rule = self.spec.arns.get(type_name)
        for action, ops in sorted(handler_permissions(self.region, type_name, operations).items()):
            if self._excluded(type_name, action, siblings, stack.previous is not None):
                continue
            use_arns = arns if rule and action.split(":", 1)[0] == rule.service else None
            self.requirements.append(Requirement(action, use_arns, f"{label} {'/'.join(sorted(ops))}"))

    def _excluded(
        self,
        type_name: str,
        action: str,
        siblings: dict[str, dict[str, Any]],
        has_previous: bool,
    ) -> bool:
        for exclusion in self.spec.exclusions:
            if exclusion.type != type_name or action not in exclusion.actions:
                continue
            if exclusion.never:
                self.forbidden[action] = exclusion.reason
                return True
            return not self._triggered(exclusion, siblings, has_previous)
        return False

    def _triggered(
        self,
        exclusion: Exclusion,
        siblings: dict[str, dict[str, Any]],
        has_previous: bool,
    ) -> bool:
        """除外の条件が崩れた（その権限が要るようになった）か。"""
        for path in exclusion.unless_property:
            for logical_id, resource in siblings.items():
                if resource["Type"] == exclusion.type and _get_path(resource.get("Properties", {}), path) is not None:
                    self._note_once(f"{logical_id} が {path} を使うため、{exclusion.type} の除外（{exclusion.reason}）は効きません")
                    return True
        # unless_changed の条件（プロパティの変更）は evaluate の _changed_exclusions で判定する。
        if exclusion.unless_changed and not has_previous:
            self._note_once(f"前のテンプレートが無いため、{'/'.join(exclusion.unless_changed)} の変更は判定していません")
        return False

    def _note_once(self, note: str) -> None:
        if note not in self.report.notes:
            self.report.notes.append(note)

    def _arns(self, stack_name: str, resolver: Resolver, logical_id: str, resource: dict[str, Any]) -> tuple[str, ...] | None:
        rule: ArnRule | None = self.spec.arns.get(resource["Type"])
        if rule is None:
            return None
        name = f"{stack_name}-{logical_id}-*"
        if rule.name_property:
            value = resource.get("Properties", {}).get(rule.name_property)
            if value is not None:
                try:
                    name = str(resolver.resolve(value))
                except TemplateError:
                    name = "*"  # 別のリソースの属性などで決まる名前。リソースでは判定しない
        return tuple(
            template.format(partition="aws", region=self.region, account=PSEUDO_ACCOUNT_ID, name=name)
            for template in rule.arns
        )

    def _validate_exclusions(self) -> None:
        for exclusion in self.spec.exclusions:
            where = f"exclusions（{exclusion.type}: {', '.join(sorted(exclusion.actions))}）"
            if exclusion.type not in self.present_types:
                self.report.config.append(f"{where}: この種類のリソースはテンプレートにありません。除外を消してください")
                continue
            known = handler_permissions(self.region, exclusion.type, STACK_OPERATIONS)
            stale = sorted(exclusion.actions - known.keys())
            if stale:
                self.report.config.append(
                    f"{where}: {', '.join(stale)} はスキーマのハンドラーの権限にありません。除外から消してください"
                )


def _changed_exclusions(spec: CheckSpec, stacks: list[StackInput]) -> list[tuple[str, str, Exclusion]]:
    """unless_changed の条件が崩れたもの（前のテンプレートからプロパティが変わったリソース）。"""
    hits = []
    for stack in stacks:
        if stack.previous is None:
            continue
        before_all = _resources(stack.previous)
        for logical_id, resource in _resources(stack.current).items():
            before = before_all.get(logical_id)
            if not before or before.get("Type") != resource["Type"]:
                continue
            for exclusion in spec.exclusions:
                if exclusion.type != resource["Type"]:
                    continue
                for path in exclusion.unless_changed:
                    if _get_path(before.get("Properties", {}), path) != _get_path(resource.get("Properties", {}), path):
                        hits.append((stack.name, logical_id, exclusion))
    return hits


def evaluate(spec: CheckSpec, region: str, statements: list[Statement], stacks: list[StackInput]) -> Report:
    report = Report()
    collector = _Collector(spec, region, report)
    collector.collect(stacks)
    requirements = collector.requirements
    for stack_name, logical_id, exclusion in _changed_exclusions(spec, stacks):
        report.notes.append(f"{stack_name}/{logical_id} の {'/'.join(exclusion.unless_changed)} が変わるため、除外（{exclusion.reason}）は効きません")
        for action in sorted(exclusion.actions):
            requirements.append(Requirement(action, None, f"{stack_name}/{logical_id}（{exclusion.type}）の変更"))

    allows = [s for s in statements if s.effect == "Allow"]
    denies = [s for s in statements if s.effect == "Deny" and not s.conditional]
    _check_missing(report, requirements, allows, denies)
    _check_excess(report, spec, requirements, allows, collector.forbidden)
    return report


def _check_missing(report: Report, requirements: list[Requirement], allows: list[Statement], denies: list[Statement]) -> None:
    missing: dict[tuple[str, str], list[str]] = {}
    for req in requirements:
        granting = [s for s in allows if s.matches_action(req.action)]
        problem = None
        if not granting:
            problem = "許可されていません"
        elif req.arns is not None and not any(s.matches_resource(arn) for s in granting for arn in req.arns):
            problem = f"{req.arns[0]} に許可されていません（許可している文: {', '.join(s.sid for s in granting)}）"
        else:
            for deny in denies:
                targets = req.arns or ("*",)
                if deny.matches_action(req.action) and any(deny.matches_resource(arn) for arn in targets):
                    problem = f"{deny.sid} で拒否されています"
        if problem:
            missing.setdefault((req.action, problem), []).append(req.source)
    for (action, problem), sources in sorted(missing.items()):
        report.missing.append(f"{action}: {problem} ← {_summarize(sources)}")


def _summarize(items: list[str]) -> str:
    unique = sorted(set(items))
    rest = f" ほか {len(unique) - _EXAMPLES} 件" if len(unique) > _EXAMPLES else ""
    return "、".join(unique[:_EXAMPLES]) + rest


def _check_excess(
    report: Report,
    spec: CheckSpec,
    requirements: list[Requirement],
    allows: list[Statement],
    forbidden: dict[str, str],
) -> None:
    required = {r.action for r in requirements}
    broad_ok = set().union(*(g.actions for g in spec.broad_resources)) if spec.broad_resources else set()
    broad_used: set[str] = set()
    for stmt in allows:
        for pattern in stmt.actions:
            _excess_action(report, stmt, pattern, required, forbidden)
        broad_used |= _excess_resources(report, stmt, requirements, broad_ok)
    for action in sorted(broad_ok - broad_used):
        report.config.append(f"broad_resources: {action} は Resource: \"*\" で許可されていません。設定から消してください")


def _excess_action(report: Report, stmt: Statement, pattern: str, required: set[str], forbidden: dict[str, str]) -> None:
    for action, reason in forbidden.items():
        if stmt.matches_action(action) and action in _expand(pattern):
            report.excess.append(f"{stmt.sid}: {action} は与えない決まりです（{reason}）")
    if "*" not in pattern and "?" not in pattern:
        if pattern not in required:
            report.excess.append(f"{stmt.sid}: {pattern} はどのリソースのデプロイにも使われません")
        return
    expanded = _expand(pattern)
    if not expanded:
        report.excess.append(f"{stmt.sid}: {pattern} は展開できないワイルドカードです。操作を列挙してください")
        return
    unneeded = sorted(expanded - required)
    if unneeded:
        examples = ", ".join(unneeded[:_EXAMPLES]) + (f" ほか {len(unneeded) - _EXAMPLES} 件" if len(unneeded) > _EXAMPLES else "")
        report.excess.append(f"{stmt.sid}: {pattern} は不要な操作も許可します（{examples}）。必要な操作だけを列挙してください")


def _expand(pattern: str) -> set[str]:
    from fnmatch import fnmatchcase

    service = pattern.split(":", 1)[0]
    if "*" in service or "?" in service:
        return set()
    actions = service_actions(service)
    if actions is None:
        return set()
    return {a for a in actions if fnmatchcase(a, pattern)}


def _excess_resources(report: Report, stmt: Statement, requirements: list[Requirement], broad_ok: set[str]) -> set[str]:
    """リソースの過剰（どのリソースにも当てはまらない、または絞れるのに * にしている）を調べる。"""
    related = [r for r in requirements if stmt.matches_action(r.action)]
    broad_used: set[str] = set()
    for pattern in stmt.resources:
        if pattern == "*":
            broad_used |= _excess_broad(report, stmt, related, broad_ok)
            continue
        used = any(r.arns is None or any(arn_matches(arn, pattern) for arn in r.arns) for r in related)
        if related and not used:
            report.excess.append(f"{stmt.sid}: {pattern} はどのリソースにも当てはまりません")
    return broad_used


def _excess_broad(report: Report, stmt: Statement, related: list[Requirement], broad_ok: set[str]) -> set[str]:
    used: set[str] = set()
    by_action: dict[str, list[Requirement]] = {}
    for req in related:
        by_action.setdefault(req.action, []).append(req)
    for action, reqs in sorted(by_action.items()):
        if action in broad_ok:
            used.add(action)
            continue
        if any(r.arns is None for r in reqs) or supports_resource_level(action) is not True:
            continue
        arns = sorted({arn for r in reqs for arn in r.arns or ()})
        report.excess.append(
            f"{stmt.sid}: {action} を Resource: \"*\" で許可しています。{', '.join(arns[:_EXAMPLES])} に絞れます"
            "（絞れない理由があれば broad_resources に書いてください）"
        )
    return used
