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

func TestBeginExistingRecordGuidance(t *testing.T) {
	t.Parallel()
	for _, task := range []string{"", "日本語 作業"} {
		t.Run(task, func(t *testing.T) {
			dir := summaryRepo(t)
			args := []string{"begin", "--allow", "input.txt", "--no-progress"}
			if task != "" {
				args = append(args, "--task", task)
			}
			var stdout, stderr bytes.Buffer
			if code := cli.RunIn(dir, args, &stdout, &stderr); code != 0 {
				t.Fatalf("開始記録の準備に失敗: %d %s / %s", code, &stdout, &stderr)
			}
			recordPath := ".workscope/" + baseline.RecordName(task)
			path := filepath.Join(dir, recordPath)
			before, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}

			for _, format := range []string{"text", "--json", "--json-summary"} {
				t.Run(format, func(t *testing.T) {
					command := args
					if format != "text" {
						command = append(args, format)
					}
					var stdout, stderr bytes.Buffer
					if code := cli.RunIn(dir, command, &stdout, &stderr); code != 2 {
						t.Fatalf("既存記録との衝突時の出力が不正: %d %s / %s", code, &stdout, &stderr)
					}
					message := stderr.String()
					if format == "text" {
						if stdout.Len() != 0 || !strings.Contains(message, recordPath) {
							t.Fatalf("通常表示の診断先か記録パスが不正: %s / %s", &stdout, &stderr)
						}
					} else {
						if !validCommandStderr(stderr.String(), 2) {
							t.Fatalf("JSON指定時の標準エラーが不正: %s", &stderr)
						}
						var result baseline.Result
						if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
							t.Fatal(err)
						}
						if result.Status != "unknown" || result.Task != task || result.Coverage.Complete || len(result.Issues) != 1 {
							t.Fatalf("衝突時のJSONの契約が不正: %+v", result)
						}
						issue := result.Issues[0]
						if issue.Code != "baseline_exists" || issue.Path != recordPath {
							t.Fatalf("既存の開始記録を識別できません: %+v", issue)
						}
						message = issue.Message
					}
					for _, want := range []string{
						"開始記録が既にあります",
						"別の作業を始める場合は --task <新しい名前>",
						"--extend --allow <パス> --reason <理由>",
						"元の --task",
						"workscope list",
						"開始状態を取り直す場合だけ --replace",
					} {
						if !strings.Contains(message, want) {
							t.Errorf("%q の案内がありません: %s", want, message)
						}
					}
				})
			}

			after, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(before, after) {
				t.Fatalf("衝突時に開始記録が変化しました: %v", err)
			}
		})
	}
}
