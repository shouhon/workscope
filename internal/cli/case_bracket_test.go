package cli_test

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"workscope/internal/cli"
)

func initCLIRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, out)
		}
	}
	runGit("init", "-q")
	runGit("config", "core.autocrlf", "false")
	if err := os.WriteFile(filepath.Join(dir, "tracked.txt"), []byte("initial\n"), 0600); err != nil {
		t.Fatal(err)
	}
	runGit("add", "tracked.txt")
	runGit("-c", "user.name=workscope-test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgsign=false", "commit", "-qm", "init")
	return dir
}

func runCLIIn(t *testing.T, dir string, args ...string) (int, string, string) {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(wd) }()
	var stdout, stderr bytes.Buffer
	code := cli.Run(args, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestHelpMentionsBracketPathsAndWildcardRestrictions(t *testing.T) {
	for _, args := range [][]string{{"--help"}, {"begin", "--help"}, {"check", "--help"}} {
		var stdout, stderr bytes.Buffer
		if code := cli.Run(args, &stdout, &stderr); code != 0 || stderr.Len() != 0 {
			t.Fatalf("%v に失敗しました: code=%d stderr=%q", args, code, stderr.String())
		}
		text := stdout.String()
		if !strings.Contains(text, "ワイルドカード（*・?）") || !strings.Contains(text, "角括弧 [] を含むパス") {
			t.Fatalf("%v のヘルプに角括弧とワイルドカードの説明がありません:\n%s", args, text)
		}
	}
}

func TestCLIBracketPathsInBeginExtendAndIncludeIgnored(t *testing.T) {
	dir := initCLIRepo(t)
	if err := os.MkdirAll(filepath.Join(dir, "app", "[id]"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "app", "i"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "app", "[id]", "page.ts"), []byte("sample\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "app", "i", "page.ts"), []byte("other\n"), 0600); err != nil {
		t.Fatal(err)
	}

	// begin --allow で角括弧パスを個別指定できる。
	code, out, _ := runCLIIn(t, dir, "begin", "--allow", "app/[id]/page.ts", "--task", "page", "--no-progress", "--json")
	if code != 0 || !strings.Contains(out, `"status":"recorded"`) {
		t.Fatalf("角括弧パスの begin に失敗: code=%d out=%s", code, out)
	}
	// 別タスクで --extend と --include-ignored を確認する。
	code, out, _ = runCLIIn(t, dir, "begin", "--allow", ".gitignore", "--no-progress", "--json")
	if code != 0 || !strings.Contains(out, `"status":"recorded"`) {
		t.Fatalf("既定 begin に失敗: code=%d out=%s", code, out)
	}
	code, out, _ = runCLIIn(t, dir, "begin", "--extend", "--allow", "app/[id]/page.ts", "--reason", "対象を追加", "--no-progress", "--json")
	if code != 0 || !strings.Contains(out, `"status":"extended"`) {
		t.Fatalf("角括弧パスの --extend に失敗: code=%d out=%s", code, out)
	}
	if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte("app/\n"), 0600); err != nil {
		t.Fatal(err)
	}
	code, out, _ = runCLIIn(t, dir, "check", "--no-progress", "--json")
	if code != 2 || !strings.Contains(out, `"code":"coverage_changed"`) || !strings.Contains(out, `"path":"app/[id]/page.ts"`) {
		t.Fatalf("coverage_changed が想定と異なります: code=%d out=%s", code, out)
	}
	code, out, _ = runCLIIn(t, dir, "check", "--include-ignored", "app/[id]/page.ts", "--include-ignored", "app/i/page.ts", "--no-progress", "--json")
	if code != 0 || !strings.Contains(out, `"status":"within_scope"`) {
		t.Fatalf("角括弧パスの --include-ignored に失敗: code=%d out=%s", code, out)
	}
	// app/i/page.ts の変更は範囲外（パターン展開されない）。
	if err := os.WriteFile(filepath.Join(dir, "app", "i", "page.ts"), []byte("changed\n"), 0600); err != nil {
		t.Fatal(err)
	}
	code, out, _ = runCLIIn(t, dir, "check", "--include-ignored", "app/[id]/page.ts", "--include-ignored", "app/i/page.ts", "--no-progress", "--json")
	if code != 1 || !strings.Contains(out, `"status":"out_of_scope"`) {
		t.Fatalf("app/i/page.ts が範囲外になりませんでした: code=%d out=%s", code, out)
	}
}

func TestCLIWindowsCaseOnlyRenameDetected(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows固有の大小文字改名テスト")
	}
	dir := initCLIRepo(t)
	if err := os.MkdirAll(filepath.Join(dir, "src"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "src", "Widget.ts"), []byte("export const id = 1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	code, out, _ := runCLIIn(t, dir, "begin", "--allow", "other.md", "--no-progress", "--json")
	if code != 0 || !strings.Contains(out, `"status":"recorded"`) {
		t.Fatalf("begin に失敗: code=%d out=%s", code, out)
	}
	if err := os.Rename(filepath.Join(dir, "src", "Widget.ts"), filepath.Join(dir, "src", "widget.ts")); err != nil {
		t.Fatal(err)
	}
	code, out, _ = runCLIIn(t, dir, "check", "--no-progress", "--json")
	var payload struct {
		Status     string `json:"status"`
		OutOfScope []struct {
			Path string `json:"path"`
			Kind string `json:"kind"`
		} `json:"out_of_scope_changes"`
	}
	if err := json.Unmarshal([]byte(out), &payload); err != nil {
		t.Fatalf("JSON解析に失敗: %v (%s)", err, out)
	}
	if code != 1 || payload.Status != "out_of_scope" || len(payload.OutOfScope) != 2 ||
		payload.OutOfScope[0].Path != "src/Widget.ts" || payload.OutOfScope[0].Kind != "deleted" ||
		payload.OutOfScope[1].Path != "src/widget.ts" || payload.OutOfScope[1].Kind != "added" {
		t.Fatalf("大小文字改名のCLI結果が不正です: code=%d payload=%+v", code, payload)
	}
}
