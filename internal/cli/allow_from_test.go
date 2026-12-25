package cli_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"workscope/internal/baseline"
	"workscope/internal/cli"
)

func TestBeginAllowFromCLI(t *testing.T) {
	t.Parallel()
	dir := summaryRepo(t)
	if err := os.WriteFile(filepath.Join(dir, "other.txt"), []byte("別ファイル"), 0600); err != nil {
		t.Fatal(err)
	}
	summaryGit(t, dir, "add", "other.txt")
	summaryGit(t, dir, "-c", "user.name=workscope-test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgsign=false", "commit", "-qm", "add other")

	runSummary(t, dir, []string{"begin", "--allow", "input.txt"}, 0)
	runSummary(t, dir, []string{"begin", "--task", "元タスク", "--allow", "input.txt"}, 0)

	// --allow-from と追加 --allow の併用（JSON）
	var stdout, stderr bytes.Buffer
	if code := cli.RunIn(dir, []string{"begin", "--task", "後続1", "--allow-from", "元タスク", "--allow", "other.txt", "--json", "--no-progress"}, &stdout, &stderr); code != 0 || stderr.Len() != 0 {
		t.Fatalf("begin --allow-from --json 失敗: %d %s %s", code, &stdout, &stderr)
	}
	var res baseline.Result
	if err := json.Unmarshal(stdout.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res.Status != "recorded" || res.Task != "後続1" || !res.Coverage.Complete {
		t.Fatalf("begin --allow-from のJSON結果が不正: %+v", res)
	}

	// --allow-from= 形式と --json-summary
	stdout.Reset()
	if code := cli.RunIn(dir, []string{"begin", "--task", "後続2", "--allow-from=元タスク", "--json-summary", "--no-progress"}, &stdout, &stderr); code != 0 || stderr.Len() != 0 {
		t.Fatalf("begin --allow-from= --json-summary 失敗: %d %s %s", code, &stdout, &stderr)
	}
	if !strings.Contains(stdout.String(), `"status":"recorded"`) {
		t.Fatalf("要約JSONが不正: %s", &stdout)
	}

	// --allow-from-default の通常表示
	stdout.Reset()
	if code := cli.RunIn(dir, []string{"begin", "--task", "後続3", "--allow-from-default", "--no-progress"}, &stdout, &stderr); code != 0 || stderr.Len() != 0 {
		t.Fatalf("begin --allow-from-default 失敗: %d %s %s", code, &stdout, &stderr)
	}
	if !strings.Contains(stdout.String(), "開始記録を保存しました") {
		t.Fatalf("通常表示が不正: %s", &stdout)
	}

	// --replace --allow-from の併用
	stdout.Reset()
	if code := cli.RunIn(dir, []string{"begin", "--task", "後続3", "--replace", "--allow-from-default", "--json", "--no-progress"}, &stdout, &stderr); code != 0 || stderr.Len() != 0 {
		t.Fatalf("--replace --allow-from-default 失敗: %d %s %s", code, &stdout, &stderr)
	}

	// 参照元不在は 2 (baseline_missing)
	stdout.Reset()
	stderr.Reset()
	if code := cli.RunIn(dir, []string{"begin", "--task", "失敗確認", "--allow-from", "存在しないタスク", "--json", "--no-progress"}, &stdout, &stderr); code != 2 || !strings.Contains(stdout.String(), `"code":"baseline_missing"`) {
		t.Fatalf("参照元不在が 2 になりません: %d %s %s", code, &stdout, &stderr)
	}

	// 引数誤りはすべて 64
	for _, bad := range [][]string{
		{"--allow-from"},
		{"--allow-from="},
		{"--allow-from", "--json"},
		{"--allow-from", "元タスク", "--allow-from", "元タスク"},
		{"--allow-from", "元タスク", "--allow-from-default"},
		{"--extend", "--allow-from", "元タスク", "--reason", "理由"},
		{"--extend", "--allow-from-default", "--reason", "理由"},
		{"--allow-from", " 空白"},
	} {
		stdout.Reset()
		stderr.Reset()
		args := append([]string{"begin", "--task", "引数確認", "--json", "--no-progress"}, bad...)
		if code := cli.RunIn(dir, args, &stdout, &stderr); code != 64 || !strings.Contains(stdout.String(), `"status":"invalid_arguments"`) {
			t.Fatalf("引数誤り %v が 64 になりません: %d %s %s", bad, code, &stdout, &stderr)
		}
	}

	// begin --help に新オプションが記載されていること
	stdout.Reset()
	stderr.Reset()
	if code := cli.RunIn(dir, []string{"begin", "--help"}, &stdout, &stderr); code != 0 || !strings.Contains(stdout.String(), "--allow-from") || !strings.Contains(stdout.String(), "--allow-from-default") {
		t.Fatalf("begin --help に新オプションがありません: %d %s", code, &stdout)
	}
}
