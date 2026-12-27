package main

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"path"
	"slices"

	"github.com/snoozers/lazy-home/internal/permcheck"
)

const (
	exitOK       = 0
	exitFindings = 1
	exitError    = 2

	// maxBaseFile は、標準入力の tar の 1 ファイルの上限（CloudFormation のテンプレートの上限は 1 MB）。
	maxBaseFile = 1 << 20
	filePerm    = 0o644
)

// check は dir の過不足を調べ、直せるものは直して書き込む。base は master との分岐点の tar（git archive の出力）。
func check(dir string, base io.Reader, out io.Writer) (code int, err error) {
	before, err := readTar(base)
	if err != nil {
		return exitError, fmt.Errorf("master 側のテンプレートを読めません: %w", err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return exitError, err
	}
	defer func() {
		if closeErr := root.Close(); closeErr != nil {
			code, err = exitError, errors.Join(err, closeErr)
		}
	}()
	files, err := readFiles(root)
	if err != nil {
		return exitError, err
	}
	res, err := permcheck.Fix(files, before)
	if err != nil {
		return exitError, err
	}
	if err := writeFiles(root, res.Changed); err != nil {
		return exitError, err
	}
	return report(out, res)
}

func report(out io.Writer, res permcheck.FixResult) (int, error) {
	var lines []string
	if len(res.Fixed) > 0 {
		lines = append(lines, fmt.Sprintf("ロールの権限の過不足を %d 件、自動で直しました。差分を確かめてください。", len(res.Fixed)))
		for _, f := range res.Fixed {
			lines = append(lines, "  "+f.String())
		}
	}
	code := exitOK
	if len(res.Remaining) > 0 {
		code = exitFindings
		lines = append(lines, fmt.Sprintf("手で直すものが %d 件あります（直し方は docs/permission-check.md）。", len(res.Remaining)))
		for _, f := range res.Remaining {
			lines = append(lines, "  "+f.String())
		}
	}
	if len(lines) == 0 {
		lines = append(lines, "ロールの権限に過不足はありません。")
	}
	for _, l := range lines {
		if _, err := fmt.Fprintln(out, l); err != nil {
			return exitError, err
		}
	}
	return code, nil
}

func readTar(r io.Reader) (permcheck.Files, error) {
	files := permcheck.Files{}
	tr := tar.NewReader(r)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		if h.Typeflag != tar.TypeReg || !permcheck.IsTemplate(h.Name) {
			continue
		}
		if h.Size > maxBaseFile {
			return nil, fmt.Errorf("%s が大きすぎます", h.Name)
		}
		if files[h.Name], err = io.ReadAll(tr); err != nil {
			return nil, err
		}
	}
	if len(files) == 0 {
		return nil, errors.New("master 側のテンプレートが 1 つもありません（make permcheck から実行してください）")
	}
	return files, nil
}

// readFiles は、検証に使うファイル（テンプレート、設定、スキーマ）を読む。
func readFiles(root *os.Root) (permcheck.Files, error) {
	files := permcheck.Files{}
	for _, pattern := range []string{"template.yaml", "infra/*.yaml", permcheck.ConfigPath, path.Join(permcheck.SchemaDir, "*.json")} {
		names, err := fs.Glob(root.FS(), pattern)
		if err != nil {
			return nil, err
		}
		for _, name := range names {
			if files[name], err = fs.ReadFile(root.FS(), name); err != nil {
				return nil, err
			}
		}
	}
	return files, nil
}

func writeFiles(root *os.Root, changed permcheck.Files) error {
	for _, name := range slices.Sorted(maps.Keys(changed)) {
		var err error
		if changed[name] == nil {
			err = root.Remove(name)
		} else {
			err = root.WriteFile(name, changed[name], filePerm)
		}
		if err != nil {
			return fmt.Errorf("%s を書けません: %w", name, err)
		}
	}
	return nil
}

// updateSchemas は、テンプレートで使っている種類のスキーマを取り直す。
func updateSchemas(ctx context.Context, dir, url string, out io.Writer) (err error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	files, err := readFiles(root)
	if err != nil {
		return err
	}
	schemas, err := permcheck.FetchSchemas(ctx, http.DefaultClient, url, files)
	if err != nil {
		return err
	}
	if err := root.MkdirAll(permcheck.SchemaDir, 0o755); err != nil {
		return err
	}
	if err := writeFiles(root, schemas); err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "%d 種類のスキーマを %s に書きました。\n", len(schemas), permcheck.SchemaDir)
	return err
}
