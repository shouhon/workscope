package cli_test

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"workscope/internal/baseline"
	"workscope/internal/cli"
)

func TestListOutputAndArguments(t *testing.T) {
	t.Parallel()
	dir := summaryRepo(t)
	for _, task := range []string{"", "文書 修正"} {
		args := []string{"begin", "--allow", "input.txt"}
		if task != "" {
			args = append(args, "--task", task)
		}
		runSummary(t, dir, args, 0)
	}
	var stdout, stderr bytes.Buffer
	if code := cli.RunIn(dir, []string{"list", "--json"}, &stdout, &stderr); code != 0 || stderr.Len() != 0 {
		t.Fatalf("一覧の実行失敗: %d %s %s", code, &stdout, &stderr)
	}
	var result baseline.ListResult
	decoder := json.NewDecoder(&stdout)
	if err := decoder.Decode(&result); err != nil || decoder.Decode(new(any)) != io.EOF {
		t.Fatalf("一覧がJSON1件ではありません: %v", err)
	}
	if result.SchemaVersion != 1 || result.Tool != "workscope" || result.Command != "list" || result.Status != "listed" || result.Root == "" || result.Issues == nil || len(result.Records) != 2 || !result.Records[0].Default || result.Records[1].Task != "文書 修正" {
		t.Fatalf("一覧の出力契約が不正: %+v", result)
	}
	stdout.Reset()
	if code := cli.RunIn(dir, []string{"list"}, &stdout, &stderr); code != 0 || !strings.Contains(stdout.String(), "既定（--task 省略）") || !strings.Contains(stdout.String(), "文書 修正") || !strings.Contains(stdout.String(), "一覧は照合結果ではありません") {
		t.Fatalf("通常表示が不正: %d %s", code, &stdout)
	}
	for _, flags := range [][]string{{"--task", "名前"}, {"--replace"}, {"--allow", "src"}, {"--json-summary"}, {"--trust-repository="}, {"--trust-repository", dir, "--trust-repository", dir}, {"--trust-repository", "relative"}} {
		stdout.Reset()
		stderr.Reset()
		args := append([]string{"list", "--json"}, flags...)
		if code := cli.RunIn(dir, args, &stdout, &stderr); code != 64 || !strings.Contains(stdout.String(), `"status":"invalid_arguments"`) || stderr.Len() != 0 {
			t.Fatalf("引数誤りが不正: %v %d %s %s", args, code, &stdout, &stderr)
		}
	}
	if code := cli.RunIn(dir, []string{"list", "--json"}, failedWriter{}, &stderr); code != 2 {
		t.Fatalf("一覧の出力失敗を成功扱いしました: %d", code)
	}
	if err := os.WriteFile(filepath.Join(dir, ".workscope", "baseline.json"), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	stderr.Reset()
	if code := cli.RunIn(dir, []string{"list", "--json"}, &stdout, &stderr); code != 2 || !strings.Contains(stdout.String(), `"status":"unknown"`) || !strings.Contains(stdout.String(), `"code":"foreign_state"`) {
		t.Fatalf("破損を正常な空一覧にしました: %d %s %s", code, &stdout, &stderr)
	}
}

func TestListCurrentHeadAndLimitCLI(t *testing.T) {
	t.Parallel()
	dir := summaryRepo(t)
	runSummary(t, dir, []string{"begin", "--allow", "input.txt"}, 0)
	time.Sleep(5 * time.Millisecond)
	runSummary(t, dir, []string{"begin", "--task", "旧タスク", "--allow", "input.txt"}, 0)
	time.Sleep(5 * time.Millisecond)

	// HEAD を進める。
	if err := os.WriteFile(filepath.Join(dir, "input.txt"), []byte("次のコミット"), 0600); err != nil {
		t.Fatal(err)
	}
	summaryGit(t, dir, "add", "input.txt")
	summaryGit(t, dir, "-c", "user.name=workscope-test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgsign=false", "commit", "-qm", "second")

	runSummary(t, dir, []string{"begin", "--task", "新タスク1", "--allow", "input.txt"}, 0)
	time.Sleep(5 * time.Millisecond)
	runSummary(t, dir, []string{"begin", "--task", "新タスク2", "--allow", "input.txt"}, 0)

	// 既定 JSON には total_count / has_more が含まれない（後方互換）。
	var stdout, stderr bytes.Buffer
	if code := cli.RunIn(dir, []string{"list", "--json"}, &stdout, &stderr); code != 0 || stderr.Len() != 0 {
		t.Fatalf("既定 list --json 失敗: %d %s %s", code, &stdout, &stderr)
	}
	if strings.Contains(stdout.String(), `"total_count"`) || strings.Contains(stdout.String(), `"has_more"`) {
		t.Fatalf("既定 list --json に不要項目が含まれました: %s", &stdout)
	}

	// --current-head --limit 1 --json
	stdout.Reset()
	if code := cli.RunIn(dir, []string{"list", "--current-head", "--limit", "1", "--json"}, &stdout, &stderr); code != 0 || stderr.Len() != 0 {
		t.Fatalf("--current-head --limit 1 --json 失敗: %d %s %s", code, &stdout, &stderr)
	}
	var filtered baseline.ListResult
	if err := json.Unmarshal(stdout.Bytes(), &filtered); err != nil {
		t.Fatal(err)
	}
	if len(filtered.Records) != 1 || filtered.Records[0].Task != "新タスク2" || filtered.TotalCount == nil || *filtered.TotalCount != 2 || filtered.HasMore == nil || !*filtered.HasMore {
		t.Fatalf("--current-head --limit 1 のJSON結果が不正: %+v", filtered)
	}

	// --limit=2 の通常表示
	stdout.Reset()
	if code := cli.RunIn(dir, []string{"list", "--limit=2"}, &stdout, &stderr); code != 0 || stderr.Len() != 0 {
		t.Fatalf("--limit=2 通常表示失敗: %d %s %s", code, &stdout, &stderr)
	}
	if !strings.Contains(stdout.String(), "2件 / 全4件") || !strings.Contains(stdout.String(), "ほか 2件あります") || !strings.Contains(stdout.String(), "一覧は照合結果ではありません") {
		t.Fatalf("--limit=2 通常表示の内容が不正: %s", &stdout)
	}

	// --current-head 単独の通常表示
	stdout.Reset()
	if code := cli.RunIn(dir, []string{"list", "--current-head"}, &stdout, &stderr); code != 0 || stderr.Len() != 0 {
		t.Fatalf("--current-head 通常表示失敗: %d %s %s", code, &stdout, &stderr)
	}
	if !strings.Contains(stdout.String(), "現在のHEADに一致") || !strings.Contains(stdout.String(), "2件") {
		t.Fatalf("--current-head 通常表示の内容が不正: %s", &stdout)
	}

	// 引数誤りはすべて 64。
	for _, bad := range [][]string{
		{"--limit"},
		{"--limit="},
		{"--limit", "0"},
		{"--limit", "-1"},
		{"--limit", "+1"},
		{"--limit", "abc"},
		{"--limit", "1", "--limit", "2"},
		{"--limit", "--json"},
	} {
		stdout.Reset()
		stderr.Reset()
		args := append([]string{"list", "--json"}, bad...)
		if code := cli.RunIn(dir, args, &stdout, &stderr); code != 64 || !strings.Contains(stdout.String(), `"status":"invalid_arguments"`) {
			t.Fatalf("引数誤り %v が 64 になりません: %d %s %s", bad, code, &stdout, &stderr)
		}
	}

	// 破損記録がある場合は --current-head --limit 1 でも隠さず 2。
	if err := os.WriteFile(filepath.Join(dir, ".workscope", "baseline.json"), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	stderr.Reset()
	if code := cli.RunIn(dir, []string{"list", "--current-head", "--limit", "1", "--json"}, &stdout, &stderr); code != 2 || !strings.Contains(stdout.String(), `"code":"foreign_state"`) {
		t.Fatalf("破損記録を絞り込みで隠しました: %d %s %s", code, &stdout, &stderr)
	}

	// list --help に新オプションが記載されていること。
	stdout.Reset()
	stderr.Reset()
	if code := cli.RunIn(dir, []string{"list", "--help"}, &stdout, &stderr); code != 0 || !strings.Contains(stdout.String(), "--current-head") || !strings.Contains(stdout.String(), "--limit") {
		t.Fatalf("list --help に新オプションがありません: %d %s", code, &stdout)
	}
}

func TestListHelpWithoutGitOrState(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("PATH", t.TempDir())
	for _, flag := range []string{"--help", "-h"} {
		var stdout, stderr bytes.Buffer
		if code := cli.Run([]string{"list", flag}, &stdout, &stderr); code != 0 || stderr.Len() != 0 || !strings.Contains(stdout.String(), "使用例:") {
			t.Fatalf("一覧のヘルプが不正: %d %s %s", code, &stdout, &stderr)
		}
	}
	var stdout, stderr bytes.Buffer
	if code := cli.Run([]string{"list", "--json", "--verbose"}, &stdout, &stderr); code != 2 || !strings.Contains(stdout.String(), `"code":"git_not_found"`) || !strings.Contains(stdout.String(), `"details":`) {
		t.Fatalf("一覧のGit診断が不正: %d %s %s", code, &stdout, &stderr)
	}
	children, err := os.ReadDir(dir)
	if err != nil || len(children) != 0 {
		t.Fatalf("一覧とヘルプが状態を作成しました: %v %v", children, err)
	}
}
