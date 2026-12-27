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

// draftDir は、標準入力の tar の中で、手順書の下書きを置く場所。
const draftDir = "draft"

// check は dir の過不足を調べ、直せるものは直して書き込む。手順書のコマンドも、直したあとのロールと比べる。
// base は master との分岐点の tar（git archive の出力）。
func check(dir string, base io.Reader, out io.Writer) (int, error) {
	return withRepo(dir, base, func(root *os.Root, files, before, _ permcheck.Files) (int, error) {
		res, err := permcheck.Fix(files, before)
		if err != nil {
			return exitError, err
		}
		if err := writeFiles(root, res.Changed); err != nil {
			return exitError, err
		}
		runbooks, err := permcheck.CheckRunbooks(res.Apply(files), before)
		if err != nil {
			return exitError, err
		}
		return printReport(out, slices.Concat(roleReport(res), runbookReport(runbooks)), len(res.Remaining)+len(runbooks.Findings))
	})
}

// checkRunbooks は手順書だけを調べる。ロールは直さない。
func checkRunbooks(dir string, base io.Reader, out io.Writer) (int, error) {
	return withRepo(dir, base, func(_ *os.Root, files, before, _ permcheck.Files) (int, error) {
		res, err := permcheck.CheckRunbooks(files, before)
		if err != nil {
			return exitError, err
		}
		return printReport(out, runbookReport(res), len(res.Findings))
	})
}

// checkDraft は、tar の draftDir にある下書きだけを調べる。
func checkDraft(dir string, base io.Reader, out io.Writer) (int, error) {
	return withRepo(dir, base, func(_ *os.Root, files, before, drafts permcheck.Files) (int, error) {
		if len(drafts) == 0 {
			return exitError, errors.New("下書きがありません（make permcheck-runbook FILE=… で実行してください）")
		}
		var lines []string
		findings := 0
		for _, name := range slices.Sorted(maps.Keys(drafts)) {
			res, err := permcheck.CheckDraft(files, before, name, drafts[name])
			if err != nil {
				return exitError, err
			}
			lines = append(lines, runbookReport(res)...)
			findings += len(res.Findings)
		}
		return printReport(out, lines, findings)
	})
}

// withRepo は、master 側の tar と、dir のファイルを読んで f に渡す。
func withRepo(dir string, base io.Reader, f func(root *os.Root, files, before, drafts permcheck.Files) (int, error)) (code int, err error) {
	before, drafts, err := readTar(base)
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
	return f(root, files, before, drafts)
}

func roleReport(res permcheck.FixResult) []string {
	var lines []string
	if len(res.Fixed) > 0 {
		lines = append(lines, fmt.Sprintf("ロールの権限の過不足を %d 件、自動で直しました。差分を確かめてください。", len(res.Fixed)))
		lines = append(lines, findingLines(res.Fixed)...)
	}
	if len(res.Remaining) > 0 {
		lines = append(lines, fmt.Sprintf("手で直すものが %d 件あります（直し方は docs/permission-check.md）。", len(res.Remaining)))
		lines = append(lines, findingLines(res.Remaining)...)
	}
	if len(lines) == 0 {
		lines = append(lines, "ロールの権限に過不足はありません。")
	}
	return lines
}

func runbookReport(res permcheck.RunbookResult) []string {
	var lines []string
	if len(res.Findings) > 0 {
		lines = append(lines, fmt.Sprintf("手順書に、直すものが %d 件あります（直し方は docs/permission-check.md 8 節）。", len(res.Findings)))
		lines = append(lines, findingLines(res.Findings)...)
	}
	if len(res.Notes) > 0 {
		lines = append(lines, "手順を実行する人に伝えること:")
		lines = append(lines, findingLines(res.Notes)...)
	}
	if res.Commands+res.Skipped == 0 {
		return append(lines, "手順書に aws コマンドが見つかりません（コンソールの操作は、目印に書いたものだけを調べます）。")
	}
	return append(lines, fmt.Sprintf("手順書の aws コマンド %d 個を調べました（ほかに、ルートユーザーで行う %d 個は比べていません）。", res.Commands, res.Skipped))
}

func findingLines(findings []permcheck.Finding) []string {
	lines := make([]string, 0, len(findings))
	for _, f := range findings {
		lines = append(lines, "  "+f.String())
	}
	return lines
}

// printReport は結果を書き、人が直すものがあれば exitFindings を返す。
func printReport(out io.Writer, lines []string, findings int) (int, error) {
	for _, l := range lines {
		if _, err := fmt.Fprintln(out, l); err != nil {
			return exitError, err
		}
	}
	if findings > 0 {
		return exitFindings, nil
	}
	return exitOK, nil
}

// readTar は、master 側のテンプレートと、手順書の下書き（draftDir の中）を読む。
func readTar(r io.Reader) (templates, drafts permcheck.Files, err error) {
	templates, drafts = permcheck.Files{}, permcheck.Files{}
	tr := tar.NewReader(r)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, nil, err
		}
		target := templates
		if path.Dir(h.Name) == draftDir {
			target = drafts
		} else if !permcheck.IsTemplate(h.Name) {
			continue
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		if h.Size > maxBaseFile {
			return nil, nil, fmt.Errorf("%s が大きすぎます", h.Name)
		}
		if target[h.Name], err = io.ReadAll(tr); err != nil {
			return nil, nil, err
		}
	}
	if len(templates) == 0 {
		return nil, nil, errors.New("master 側のテンプレートが 1 つもありません（make permcheck から実行してください）")
	}
	return templates, drafts, nil
}

// readFiles は、検証に使うファイル（テンプレート、設定、スキーマ、手順書）を読む。
func readFiles(root *os.Root) (permcheck.Files, error) {
	files := permcheck.Files{}
	for _, pattern := range []string{"template.yaml", "infra/*.yaml", permcheck.ConfigPath, permcheck.CommandsPath, path.Join(permcheck.SchemaDir, "*.json"), "README.md", "docs/*.md"} {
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
