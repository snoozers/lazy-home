package permcheck

import (
	"bytes"
	"errors"
	"fmt"

	"go.yaml.in/yaml/v3"
)

// 検証の設定とスキーマの場所（リポジトリの直下から）。
const (
	ConfigPath = "tools/permcheck/config.yaml"
	SchemaDir  = "tools/permcheck/schemas"
)

const typeRole = "AWS::IAM::Role"

// config は tools/permcheck/config.yaml の中身。書き方は docs/permission-check.md。
type config struct {
	Region             string              `yaml:"region"`
	Checks             []check             `yaml:"checks"`
	UncheckedTemplates []uncheckedTemplate `yaml:"unchecked_templates"`
	Types              map[string]typeRule `yaml:"types"`
}

// check は、テンプレートと、それをデプロイするロールの組み合わせ。
type check struct {
	Name       string      `yaml:"name"`
	Template   string      `yaml:"template"`
	Stack      string      `yaml:"stack"`
	Role       roleRef     `yaml:"role"`
	Operations []operation `yaml:"operations"`
}

type roleRef struct {
	Template string `yaml:"template"`
	Resource string `yaml:"resource"`
	Stack    string `yaml:"stack"`
}

// operation は、テンプレートからは分からない操作（デプロイの道具が呼ぶもの、人の手作業）。
type operation struct {
	Reason    string   `yaml:"reason"`
	Actions   []string `yaml:"actions"`
	Resources []string `yaml:"resources"`
}

type uncheckedTemplate struct {
	Template string `yaml:"template"`
	Reason   string `yaml:"reason"`
}

// typeRule は、リソースの種類ごとの ARN の作り方と除外。
type typeRule struct {
	// Service は、ARNs を対象にする操作の接頭辞（例: sns）。
	Service string `yaml:"service"`
	// Ref は !Ref の値のひな形。ARNs は対象の ARN のひな形で、先頭を !GetAtt X.Arn の値にも使う。
	Ref  string   `yaml:"ref"`
	ARNs []string `yaml:"arns"`
	// ActionARNs は、ほかのサービスの操作（iam:PassRole など）の対象の ARN のひな形。
	ActionARNs map[string][]string `yaml:"action_arns"`
	Unscoped   []reasoned          `yaml:"unscoped"`
	Extra      []reasoned          `yaml:"extra"`
	Exclusions []exclusion         `yaml:"exclusions"`
}

// reasoned は理由付きの操作の一覧。
type reasoned struct {
	Reason  string   `yaml:"reason"`
	Actions []string `yaml:"actions"`
}

// exclusion は、スキーマにはあるが要らない操作。条件が崩れたら要るものに戻る。
type exclusion struct {
	Reason  string   `yaml:"reason"`
	Actions []string `yaml:"actions"`
	// UnlessProperty のどれかを使っていれば、除外しない。
	UnlessProperty []string `yaml:"unless_property"`
	// UnlessChanged のどれかが master から変わっていれば、除外しない。
	UnlessChanged []string `yaml:"unless_changed"`
	// Never なら、要っても与えない。
	Never bool `yaml:"never"`
}

func parseConfig(data []byte) (*config, error) {
	if data == nil {
		return nil, fmt.Errorf("%s がありません", ConfigPath)
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	var c config
	if err := dec.Decode(&c); err != nil {
		return nil, fmt.Errorf("%s を読めません: %w", ConfigPath, err)
	}
	if err := c.validate(); err != nil {
		return nil, fmt.Errorf("%s: %w", ConfigPath, err)
	}
	return &c, nil
}

func (c *config) validate() error {
	if c.Region == "" || len(c.Checks) == 0 {
		return errors.New("region と checks が要ります")
	}
	for _, ch := range c.Checks {
		if ch.Name == "" || ch.Template == "" || ch.Stack == "" || ch.Role.Template == "" || ch.Role.Resource == "" || ch.Role.Stack == "" {
			return fmt.Errorf("checks の %q: name / template / stack / role をそろえてください", ch.Name)
		}
		for _, op := range ch.Operations {
			if op.Reason == "" || len(op.Actions) == 0 || len(op.Resources) == 0 {
				return fmt.Errorf("checks の %q の operations（%v）: reason / actions / resources をそろえてください", ch.Name, op.Actions)
			}
		}
	}
	for _, u := range c.UncheckedTemplates {
		if u.Template == "" || u.Reason == "" {
			return fmt.Errorf("unchecked_templates の %q: template と reason をそろえてください", u.Template)
		}
	}
	for name, rule := range c.Types {
		if err := rule.validate(); err != nil {
			return fmt.Errorf("types の %s: %w", name, err)
		}
	}
	return nil
}

func (r typeRule) validate() error {
	if r.Service == "" || r.Ref == "" || len(r.ARNs) == 0 {
		return errors.New("service / ref / arns をそろえてください")
	}
	for _, list := range [][]reasoned{r.Unscoped, r.Extra} {
		for _, item := range list {
			if item.Reason == "" || len(item.Actions) == 0 {
				return fmt.Errorf("%v: reason と actions をそろえてください", item.Actions)
			}
		}
	}
	for _, e := range r.Exclusions {
		if e.Reason == "" || len(e.Actions) == 0 {
			return fmt.Errorf("exclusions の %v: reason と actions をそろえてください", e.Actions)
		}
		conditions := 0
		for _, used := range []bool{len(e.UnlessProperty) > 0, len(e.UnlessChanged) > 0, e.Never} {
			if used {
				conditions++
			}
		}
		if conditions > 1 {
			return fmt.Errorf("exclusions の %v: 条件は 1 つだけ書けます", e.Actions)
		}
	}
	return nil
}
