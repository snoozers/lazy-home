"""permcheck の判定のテスト。小さなテンプレートとロールで、不足・過剰・設定の誤りを確かめる。"""

from __future__ import annotations

import subprocess
from pathlib import Path

import pytest

from permcheck.__main__ import EXIT_ERROR, EXIT_FAILED, EXIT_OK, main

REPO_ROOT = Path(__file__).resolve().parents[3]

LOG_GROUP_ACTIONS = [
    "logs:CreateLogGroup",
    "logs:DeleteLogGroup",
    "logs:DescribeLogGroups",
    "logs:ListTagsForResource",
    "logs:PutRetentionPolicy",
    "logs:DeleteRetentionPolicy",
    "logs:TagResource",
    "logs:UntagResource",
]
LOG_GROUP_EXCLUSIONS = """
      - type: AWS::Logs::LogGroup
        reason: テスト用（使わないプロパティ）
        actions: [logs:AssociateKmsKey, logs:DisassociateKmsKey, logs:PutDataProtectionPolicy, logs:GetDataProtectionPolicy,
                  logs:DeleteDataProtectionPolicy, logs:PutIndexPolicy, logs:DeleteIndexPolicy, logs:DescribeIndexPolicies,
                  logs:PutResourcePolicy, logs:DeleteResourcePolicy, logs:DescribeResourcePolicies,
                  logs:PutBearerTokenAuthentication, logs:PutLogGroupDeletionProtection, logs:CreateLogDelivery,
                  firehose:TagDeliveryStream, s3:REST.PUT.OBJECT]
"""


def _role(actions: list[str], resource: str = "arn:${AWS::Partition}:logs:${AWS::Region}:${AWS::AccountId}:log-group:app*") -> str:
    lines = "\n".join(f"                  - {a}" for a in actions)
    return f"""AWSTemplateFormatVersion: "2010-09-09"
Resources:
  DeployRole:
    Type: AWS::IAM::Role
    Properties:
      AssumeRolePolicyDocument: {{}}
      Policies:
        - PolicyName: deploy
          PolicyDocument:
            Statement:
              - Sid: Logs
                Effect: Allow
                Action:
{lines}
                Resource: !Sub {resource}
"""


def _stack(names: list[str], extra: str = "") -> str:
    body = "".join(
        f"""  Log{i}:
    Type: AWS::Logs::LogGroup
    Properties:
      LogGroupName: {name}
{extra}"""
        for i, name in enumerate(names)
    )
    return f'AWSTemplateFormatVersion: "2010-09-09"\nResources:\n{body}'


def _config(exclusions: str = LOG_GROUP_EXCLUSIONS, extra: str = "") -> str:
    return f"""region: ap-northeast-1
checks:
  - name: test
    role: {{template: role.yaml, resource: DeployRole}}
    stacks:
      - {{name: app, template: stack.yaml}}
    arns:
      AWS::Logs::LogGroup:
        service: logs
        name_property: LogGroupName
        arns: ["arn:{{partition}}:logs:{{region}}:{{account}}:log-group:{{name}}"]
    exclusions:{exclusions}
{extra}"""


def _write(tmp_path: Path, role: str, stack: str, config: str | None = None) -> Path:
    (tmp_path / "role.yaml").write_text(role, encoding="utf-8")
    (tmp_path / "stack.yaml").write_text(stack, encoding="utf-8")
    (tmp_path / "config.yaml").write_text(config or _config(), encoding="utf-8")
    return tmp_path


def _run(root: Path, *extra: str) -> int:
    return main(["check", "--root", str(root), "--config", "config.yaml", *extra])


def test_passes_when_role_matches_requirements(tmp_path, capsys):
    root = _write(tmp_path, _role(LOG_GROUP_ACTIONS), _stack(["app-logs"]))

    assert _run(root) == EXIT_OK
    assert "過不足はありません" in capsys.readouterr().out


def test_reports_missing_action(tmp_path, capsys):
    actions = [a for a in LOG_GROUP_ACTIONS if a != "logs:PutRetentionPolicy"]
    root = _write(tmp_path, _role(actions), _stack(["app-logs"]))

    assert _run(root) == EXIT_FAILED
    assert "logs:putretentionpolicy: 許可されていません" in capsys.readouterr().out


def test_reports_missing_resource_when_name_is_not_covered(tmp_path, capsys):
    root = _write(tmp_path, _role(LOG_GROUP_ACTIONS), _stack(["other-logs"]))

    assert _run(root) == EXIT_FAILED
    assert "log-group:other-logs に許可されていません" in capsys.readouterr().out


def test_reports_unused_action_as_excess(tmp_path, capsys):
    root = _write(tmp_path, _role([*LOG_GROUP_ACTIONS, "logs:PutLogEvents"]), _stack(["app-logs"]))

    assert _run(root) == EXIT_FAILED
    assert "logs:putlogevents はどのリソースのデプロイにも使われません" in capsys.readouterr().out


def test_reports_wildcard_that_grants_unneeded_actions(tmp_path, capsys):
    root = _write(tmp_path, _role(["logs:*"]), _stack(["app-logs"]))

    assert _run(root) == EXIT_FAILED
    assert "logs:* は不要な操作も許可します" in capsys.readouterr().out


def test_reports_resource_pattern_that_matches_nothing(tmp_path, capsys):
    role = _role(LOG_GROUP_ACTIONS).replace("log-group:app*", "log-group:app*\n                  - arn:aws:logs:*:*:log-group:old")
    role = role.replace("Resource: !Sub arn", "Resource:\n                  - !Sub arn")
    root = _write(tmp_path, role, _stack(["app-logs"]))

    assert _run(root) == EXIT_FAILED
    assert "log-group:old はどのリソースにも当てはまりません" in capsys.readouterr().out


def test_exclusion_stops_applying_when_property_is_used(tmp_path, capsys):
    exclusions = LOG_GROUP_EXCLUSIONS.replace(
        "        reason: テスト用（使わないプロパティ）\n        actions: [logs:AssociateKmsKey, logs:DisassociateKmsKey, ",
        "        unless_property: [KmsKeyId]\n        reason: KMS を使わない\n        actions: [logs:AssociateKmsKey, logs:DisassociateKmsKey]\n"
        "      - type: AWS::Logs::LogGroup\n        reason: テスト用（使わないプロパティ）\n        actions: [",
    )
    stack = _stack(["app-logs"], extra="      KmsKeyId: arn:aws:kms:ap-northeast-1:123456789012:key/x\n")
    root = _write(tmp_path, _role(LOG_GROUP_ACTIONS), stack, _config(exclusions))

    assert _run(root) == EXIT_FAILED
    out = capsys.readouterr().out
    assert "logs:associatekmskey: 許可されていません" in out
    assert "KmsKeyId を使うため" in out


def test_never_exclusion_rejects_granted_action(tmp_path, capsys):
    exclusions = LOG_GROUP_EXCLUSIONS + "      - type: AWS::Logs::LogGroup\n        never: true\n        reason: 消させない\n        actions: [logs:DeleteLogGroup]\n"
    root = _write(tmp_path, _role(LOG_GROUP_ACTIONS), _stack(["app-logs"]), _config(exclusions))

    assert _run(root) == EXIT_FAILED
    assert "logs:deleteloggroup は与えない決まりです（消させない）" in capsys.readouterr().out


def test_stale_exclusion_is_a_config_error(tmp_path, capsys):
    exclusions = LOG_GROUP_EXCLUSIONS + "      - type: AWS::SNS::Topic\n        reason: もう無い\n        actions: [sns:PutDataProtectionPolicy]\n"
    root = _write(tmp_path, _role(LOG_GROUP_ACTIONS), _stack(["app-logs"]), _config(exclusions))

    assert _run(root) == EXIT_FAILED
    assert "この種類のリソースはテンプレートにありません" in capsys.readouterr().out


def test_tooling_actions_are_required(tmp_path, capsys):
    extra = "    tooling:\n      - reason: sam deploy\n        actions: [cloudformation:DescribeStacks]\n"
    root = _write(tmp_path, _role(LOG_GROUP_ACTIONS), _stack(["app-logs"]), _config(extra=extra))

    assert _run(root) == EXIT_FAILED
    assert "cloudformation:describestacks: 許可されていません ← デプロイの道具（sam deploy）" in capsys.readouterr().out


def test_config_requires_reason(tmp_path, capsys):
    exclusions = "\n      - type: AWS::Logs::LogGroup\n        actions: [logs:AssociateKmsKey]\n"
    root = _write(tmp_path, _role(LOG_GROUP_ACTIONS), _stack(["app-logs"]), _config(exclusions))

    assert _run(root) == EXIT_ERROR
    assert "reason" in capsys.readouterr().err


def _git(root: Path, *args: str) -> None:
    subprocess.run(["git", "-C", str(root), *args], check=True, capture_output=True)


def test_removed_resource_keeps_delete_permissions_until_deployed(tmp_path, capsys):
    role = _role(LOG_GROUP_ACTIONS).replace(
        "Resource: !Sub arn:${AWS::Partition}:logs:${AWS::Region}:${AWS::AccountId}:log-group:app*",
        "Resource:\n                  - arn:aws:logs:ap-northeast-1:123456789012:log-group:old-logs"
        "\n                  - arn:aws:logs:ap-northeast-1:123456789012:log-group:new-logs",
    )
    root = _write(tmp_path, role, _stack(["old-logs"]))
    _git(root, "init", "-q")
    _git(root, "add", "stack.yaml")
    _git(root, "-c", "user.email=t@example.com", "-c", "user.name=t", "commit", "-q", "-m", "base")
    (root / "stack.yaml").write_text(_stack(["new-logs"]).replace("Log0", "NewLog"), encoding="utf-8")

    # 前のテンプレートと比べると、外した old-logs の削除にロールの許可が要る（過剰ではない）。
    assert _run(root, "--base-ref", "HEAD") == EXIT_OK
    assert "過不足はありません" in capsys.readouterr().out
    # デプロイが済んで前のテンプレートからも消えたら、old-logs への許可は過剰になる。
    assert _run(root) == EXIT_FAILED
    assert "log-group:old-logs はどのリソースにも当てはまりません" in capsys.readouterr().out


def test_deployed_command_ignores_comments(tmp_path, capsys):
    (tmp_path / "repo.yaml").write_text("# comment\nResources:\n  A:\n    Type: AWS::SNS::Topic\n", encoding="utf-8")
    (tmp_path / "deployed.yaml").write_text("Resources:\n  A:\n    Type: AWS::SNS::Topic\n", encoding="utf-8")

    code = main(["deployed", "--repo", str(tmp_path / "repo.yaml"), "--deployed", str(tmp_path / "deployed.yaml")])

    assert code == EXIT_OK


def test_deployed_command_reports_changed_resources(tmp_path, capsys):
    (tmp_path / "repo.yaml").write_text("Resources:\n  A:\n    Type: AWS::SNS::Topic\n", encoding="utf-8")
    (tmp_path / "deployed.yaml").write_text("Resources:\n  B:\n    Type: AWS::SNS::Topic\n", encoding="utf-8")

    code = main(["deployed", "--repo", str(tmp_path / "repo.yaml"), "--deployed", str(tmp_path / "deployed.yaml")])

    assert code == EXIT_FAILED
    assert "違うリソース: A, B" in capsys.readouterr().out


@pytest.mark.skipif(not (REPO_ROOT / "infra" / "deploy-permissions.yaml").exists(), reason="リポジトリの外")
def test_repository_deploy_role_has_no_excess_or_shortage():
    assert main(["check", "--root", str(REPO_ROOT)]) == EXIT_OK
