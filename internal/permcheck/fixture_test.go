package permcheck

import (
	"maps"
	"strings"
	"testing"
)

// テスト用の小さなリポジトリ。アプリのスタック（app.yaml）を、infra/role.yaml の DeployRole でデプロイする。
const (
	appPath    = "app.yaml"
	rolePath   = "infra/role.yaml"
	topicSch   = SchemaDir + "/aws-sns-topic.json"
	fnSch      = SchemaDir + "/aws-lambda-function.json"
	appFixture = `Resources:
  AlertTopic:
    Type: AWS::SNS::Topic
    Properties:
      TopicName: alerts
  Wake:
    Type: AWS::Lambda::Function
    Properties:
      FunctionName: !Sub "${AWS::StackName}-wake"
      Code: build/wake
      Role: !GetAtt WakeRole.Arn
`
	roleFixture = `Parameters:
  Topic:
    Type: String
    Default: alerts
Resources:
  DeployRole:
    Type: AWS::IAM::Role
    Properties:
      Policies:
        - PolicyName: deploy
          PolicyDocument:
            Statement:
              # スタックの操作。
              - Sid: Stack
                Effect: Allow
                Action: cloudformation:DescribeStacks
                Resource: !Sub arn:${AWS::Partition}:cloudformation:${AWS::Region}:${AWS::AccountId}:stack/app/*
              # ---- 通知 ----
              # トピックの操作。
              - Sid: Topic
                Effect: Allow
                Action:
                  - sns:CreateTopic
                  # 読み取り。
                  - sns:GetTopicAttributes
                  - sns:DeleteTopic
                Resource: !Sub arn:${AWS::Partition}:sns:${AWS::Region}:${AWS::AccountId}:${Topic}
              - Sid: Function
                Effect: Allow
                Action:
                  - lambda:CreateFunction
                  - lambda:DeleteFunction
                Resource: !Sub arn:${AWS::Partition}:lambda:${AWS::Region}:${AWS::AccountId}:function:app-wake
              - Sid: PassRole
                Effect: Allow
                Action: iam:PassRole
                Resource: !Sub arn:${AWS::Partition}:iam::${AWS::AccountId}:role/app-WakeRole-*
                Condition:
                  StringEquals:
                    iam:PassedToService: lambda.amazonaws.com
`
	configFixture = `region: ap-northeast-1
checks:
  - name: 自動デプロイ
    template: app.yaml
    stack: app
    role: {template: infra/role.yaml, resource: DeployRole, stack: bootstrap}
    operations:
      - reason: deploy.yml がスタックの状態を読む
        actions: [cloudformation:DescribeStacks]
        resources: ["arn:{partition}:cloudformation:{region}:{account}:stack/app/*"]
unchecked_templates:
  - template: infra/role.yaml
    reason: ルートがデプロイする
types:
  AWS::SNS::Topic:
    service: sns
    ref: "arn:{partition}:sns:{region}:{account}:{TopicName}"
    arns: ["arn:{partition}:sns:{region}:{account}:{TopicName}"]
    exclusions:
      - reason: トピックを KMS で暗号化しない
        unless_property: [KmsMasterKeyId]
        actions: [kms:Decrypt]
  AWS::Lambda::Function:
    service: lambda
    ref: "{FunctionName}"
    arns: ["arn:{partition}:lambda:{region}:{account}:function:{FunctionName}"]
    action_arns:
      iam:PassRole: ["{Role}"]
    exclusions:
      - reason: タイムアウトは変えない
        unless_changed: [Timeout]
        actions: [lambda:UpdateFunctionConfiguration]
      - reason: 関数を直接動かさせない
        never: true
        actions: [lambda:InvokeFunction]
  AWS::IAM::Role:
    service: iam
    ref: "{RoleName}"
    arns: ["arn:{partition}:iam::{account}:role/{RoleName}"]
`
)

func fixture() Files {
	return Files{
		appPath:    []byte(appFixture + "  WakeRole:\n    Type: AWS::IAM::Role\n    Properties: {}\n"),
		rolePath:   []byte(roleFixture),
		ConfigPath: []byte(configFixture),
		topicSch:   []byte(`{"typeName":"AWS::SNS::Topic","properties":["KmsMasterKeyId","TopicName"],"handlers":{"create":["sns:CreateTopic","kms:Decrypt"],"read":["sns:GetTopicAttributes"],"delete":["sns:DeleteTopic"]}}`),
		fnSch:      []byte(`{"typeName":"AWS::Lambda::Function","properties":["Code","FunctionName","Role","Timeout"],"handlers":{"create":["lambda:CreateFunction","iam:PassRole"],"update":["lambda:UpdateFunctionConfiguration","lambda:InvokeFunction"],"delete":["lambda:DeleteFunction"]}}`),
		// WakeRole は要る操作を空にして、ほかのテストの邪魔をしないようにする。
		SchemaDir + "/aws-iam-role.json": []byte(`{"typeName":"AWS::IAM::Role","handlers":{"read":[]}}`),
	}
}

// edit は、path の中の old をちょうど 1 か所だけ new に置き換えた写しを返す。
func edit(t *testing.T, f Files, path, old, replacement string) Files {
	t.Helper()
	if n := strings.Count(string(f[path]), old); n != 1 {
		t.Fatalf("%s に %q が %d か所ある（1 か所のはず）", path, old, n)
	}
	out := maps.Clone(f)
	out[path] = []byte(strings.Replace(string(f[path]), old, replacement, 1))
	return out
}

func evaluate(t *testing.T, cur, base Files) []Finding {
	t.Helper()
	got, err := Evaluate(cur, base)
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	return got
}

// wantFindings は、指摘が want と同じ数・同じ順で、それぞれの文に含まれることを確かめる。
func wantFindings(t *testing.T, got []Finding, want ...string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("指摘が %d 件, want %d 件\n%s", len(got), len(want), joinFindings(got))
	}
	for i, w := range want {
		if !strings.Contains(got[i].String(), w) {
			t.Errorf("指摘[%d] = %s\nwant %q を含む", i, got[i], w)
		}
	}
}

func joinFindings(fs []Finding) string {
	lines := make([]string, 0, len(fs))
	for _, f := range fs {
		lines = append(lines, f.String())
	}
	return strings.Join(lines, "\n")
}
