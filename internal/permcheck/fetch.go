package permcheck

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
)

// SchemaURL は、AWS が公開しているリソーススキーマ（全種類の zip）。認証は要らない。
const SchemaURL = "https://schema.cloudformation.ap-northeast-1.amazonaws.com/CloudformationSchema.zip"

// 読み込む大きさの上限。壊れた応答や、展開すると巨大になる zip でメモリを使い切らないため。
const (
	maxZipBytes    = 100 << 20
	maxSchemaBytes = 10 << 20
)

// FetchSchemas は、テンプレートで使っている種類のスキーマを取り、検証に使う部分だけにして返す。
func FetchSchemas(ctx context.Context, client *http.Client, url string, files Files) (Files, error) {
	types, err := usedTypes(files)
	if err != nil {
		return nil, err
	}
	data, err := download(ctx, client, url)
	if err != nil {
		return nil, fmt.Errorf("スキーマを取れません: %w", err)
	}
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("スキーマの zip を読めません: %w", err)
	}
	out := Files{}
	for _, typ := range types {
		body, err := trimSchema(archive, typ)
		if err != nil {
			return nil, err
		}
		out[schemaPath(typ)] = body
	}
	return out, nil
}

func usedTypes(files Files) ([]string, error) {
	cfg, err := parseConfig(files[ConfigPath])
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for _, ch := range cfg.Checks {
		t, err := parseTemplate(ch.Template, ch.Stack, files[ch.Template], cfg)
		if err != nil {
			return nil, err
		}
		for _, r := range t.resources {
			seen[r.typ] = true
		}
	}
	return slices.Sorted(maps.Keys(seen)), nil
}

func download(ctx context.Context, client *http.Client, url string) (_ []byte, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, res.Body.Close()) }()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", res.StatusCode)
	}
	return readLimited(res.Body, maxZipBytes)
}

func readLimited(r io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("大きすぎます（上限 %d バイト）", limit)
	}
	return data, nil
}

// trimSchema は、zip の中のスキーマから、デプロイで使うハンドラーの権限だけを取り出す。
func trimSchema(archive *zip.Reader, typ string) (_ []byte, err error) {
	name := schemaFile(typ)
	f, err := archive.Open(name)
	if err != nil {
		return nil, fmt.Errorf("%s のスキーマが zip にありません: %w", typ, err)
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	data, err := readLimited(f, maxSchemaBytes)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	var raw struct {
		TypeName   string                     `json:"typeName"`
		Properties map[string]json.RawMessage `json:"properties"`
		Handlers   map[string]struct {
			Permissions []string `json:"permissions"`
		} `json:"handlers"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("%s を読めません: %w", name, err)
	}
	s := schema{TypeName: raw.TypeName, Properties: slices.Sorted(maps.Keys(raw.Properties)), Handlers: map[string][]string{}}
	for _, h := range deployHandlers {
		if perms := raw.Handlers[h].Permissions; len(perms) > 0 {
			s.Handlers[h] = slices.Compact(slices.Sorted(slices.Values(perms)))
		}
	}
	if s.TypeName != typ || len(s.Handlers) == 0 {
		return nil, fmt.Errorf("%s は %s のスキーマではないか、handlers がありません", name, typ)
	}
	out, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(out, '\n'), nil
}
