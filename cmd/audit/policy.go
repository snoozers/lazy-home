package main

import (
	"encoding/json"
	"fmt"
	"strings"
)

// apiGatewayService は、起床 API から Lambda を呼ぶときのプリンシパル。
const apiGatewayService = "apigateway.amazonaws.com"

type policyDocument struct {
	Statement []policyStatement `json:"Statement"`
}

type policyStatement struct {
	Sid       string                                `json:"Sid"`
	Effect    string                                `json:"Effect"`
	Principal json.RawMessage                       `json:"Principal"`
	Condition map[string]map[string]json.RawMessage `json:"Condition"`
}

// unexpectedStatements は、Lambda のリソースポリシーのうち、起床 API（apiID）以外からの呼び出しを許す Allow 文の Sid を返す。
// 許すのは、プリンシパルが API Gateway だけで、AWS:SourceArn がこの API に絞られている文だけ。
func unexpectedStatements(policy, apiID string) ([]string, error) {
	var doc policyDocument
	if err := json.Unmarshal([]byte(policy), &doc); err != nil {
		return nil, fmt.Errorf("JSON として読めません: %w", err)
	}

	var open []string
	for _, s := range doc.Statement {
		if s.Effect != "Allow" {
			continue
		}
		if !isOnlyAPIGateway(s.Principal) || !sourceArnIsAPI(s.Condition, apiID) {
			open = append(open, s.Sid)
		}
	}
	return open, nil
}

// isOnlyAPIGateway は、プリンシパルが {"Service": "apigateway.amazonaws.com"} だけかを返す。
// "*" や AWS アカウント、ほかのサービスが含まれていれば false。
func isOnlyAPIGateway(raw json.RawMessage) bool {
	var principal map[string]json.RawMessage
	if err := json.Unmarshal(raw, &principal); err != nil {
		return false // "*" などの文字列
	}
	if len(principal) != 1 {
		return false
	}
	services, ok := stringOrList(principal["Service"])
	return ok && len(services) == 1 && services[0] == apiGatewayService
}

// sourceArnIsAPI は、条件の AWS:SourceArn（ArnLike / ArnEquals）がすべて apiID の API のものかを返す。
func sourceArnIsAPI(cond map[string]map[string]json.RawMessage, apiID string) bool {
	marker := ":" + apiID + "/"
	var arns []string
	for _, op := range []string{"ArnLike", "ArnEquals"} {
		for key, raw := range cond[op] {
			if !strings.EqualFold(key, "AWS:SourceArn") {
				continue
			}
			values, ok := stringOrList(raw)
			if !ok {
				return false
			}
			arns = append(arns, values...)
		}
	}
	if len(arns) == 0 {
		return false
	}
	for _, arn := range arns {
		if !strings.Contains(arn, marker) {
			return false
		}
	}
	return true
}

// stringOrList は、IAM ポリシーで文字列か文字列の配列のどちらでも書ける値を読む。
func stringOrList(raw json.RawMessage) ([]string, bool) {
	var one string
	if err := json.Unmarshal(raw, &one); err == nil {
		return []string{one}, true
	}
	var many []string
	if err := json.Unmarshal(raw, &many); err == nil {
		return many, true
	}
	return nil, false
}
