package permcheck

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// schema は、CloudFormation のリソーススキーマのうち、検証に使う部分だけ。
// Properties は最上位のプロパティ名（除外の条件の書き間違いを見つけるため）。
// Handlers は、操作（create / read / update / delete / list）ごとの、要る IAM の操作。
type schema struct {
	TypeName   string              `json:"typeName"`
	Properties []string            `json:"properties"`
	Handlers   map[string][]string `json:"handlers"`
}

var (
	deployHandlers = []string{"create", "read", "update", "delete"}
	removeHandlers = []string{"read", "delete"}
)

// schemaPath は種類名からスキーマの場所を作る（AWS が配る zip の中のファイル名と同じ）。
func schemaPath(typ string) string {
	return SchemaDir + "/" + schemaFile(typ)
}

func schemaFile(typ string) string {
	return strings.ToLower(strings.ReplaceAll(typ, "::", "-")) + ".json"
}

func loadSchema(files Files, typ string) (schema, error) {
	data := files[schemaPath(typ)]
	if data == nil {
		return schema{}, fmt.Errorf("%s のスキーマ（%s）がありません。make permcheck-schemas で取ってください", typ, schemaPath(typ))
	}
	var s schema
	if err := json.Unmarshal(data, &s); err != nil {
		return schema{}, fmt.Errorf("%s を読めません: %w", schemaPath(typ), err)
	}
	if s.TypeName != typ || len(s.Handlers) == 0 {
		return schema{}, fmt.Errorf("%s は %s のスキーマではないか、handlers がありません", schemaPath(typ), typ)
	}
	return s, nil
}

// permission は、要る操作と、それを使うハンドラー。
type permission struct {
	action   string
	handlers []string
}

// permissions は、handlers で要る操作を名前順に返す。大文字と小文字だけが違うものは 1 つにまとめる。
func (s schema) permissions(handlers []string) []permission {
	byKey := map[string]*permission{}
	var keys []string
	for _, h := range handlers {
		for _, action := range s.Handlers[h] {
			key := strings.ToLower(action)
			p, ok := byKey[key]
			if !ok {
				p = &permission{action: action}
				byKey[key] = p
				keys = append(keys, key)
			}
			if !slices.Contains(p.handlers, h) {
				p.handlers = append(p.handlers, h)
			}
		}
	}
	slices.Sort(keys)
	out := make([]permission, 0, len(keys))
	for _, k := range keys {
		out = append(out, *byKey[k])
	}
	return out
}

// checkExclusions は、除外に書いた操作とプロパティがスキーマにあることを確かめる。
// 名前が違うと、除外が効かない、または条件が崩れたことに気づけない。
func (s schema) checkExclusions(exclusions []exclusion) error {
	known := s.permissions(deployHandlers)
	for _, e := range exclusions {
		for _, action := range e.Actions {
			if !slices.ContainsFunc(known, func(p permission) bool { return strings.EqualFold(p.action, action) }) {
				return fmt.Errorf("%s はスキーマに無いので、exclusions から消してください", action)
			}
		}
		for _, path := range slices.Concat(e.UnlessProperty, e.UnlessChanged) {
			if top, _, _ := strings.Cut(path, "."); !slices.Contains(s.Properties, top) {
				return fmt.Errorf("exclusions の条件の %s というプロパティはスキーマにありません", path)
			}
		}
	}
	return nil
}
