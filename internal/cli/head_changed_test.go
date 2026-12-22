package cli_test

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"workscope/internal/baseline"
	"workscope/internal/cli"
)

func TestCLIHeadChangedVerboseDetailsAndDefaultOutputPreserved(t *testing.T) {
	t.Parallel()
	const (
		secretBranch  = "secret-cli-branch-24"
		secretMessage = "secret-cli-commit-24"
		secretRemote  = "https://example.invalid/secret-cli-24/repo.git"
		secretContent = "secret-cli-body-24"
	)

	dir := t.TempDir()
	runGit := func(args ...string) string {
		t.Helper()
		output, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v 失敗: %v %s", args, err, output)
		}
		return strings.TrimSpace(string(output))
	}
	runGit("init", "-q", "--initial-branch="+secretBranch, "--template="+t.TempDir())
	runGit("config", "core.autocrlf", "false")
	runGit("config", "core.hooksPath", t.TempDir())
	runGit("remote", "add", "origin", secretRemote)
	for name, body := range map[string]string{
		".gitignore": "/.workscope/\n",
		"one.txt":    "initial-one\n",
		"two.txt":    "initial-two\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	runGit("add", ".")
	runGit("-c", "user.name=workscope-test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgsign=false", "commit", "-qm", "initial")
	headBefore := runGit("rev-parse", "--verify", "HEAD")

	var stdout, stderr bytes.Buffer
	if code := cli.RunIn(dir, []string{"begin", "--task", "resume", "--allow", "one.txt", "--json-summary", "--no-progress"}, &stdout, &stderr); code != 0 || stderr.Len() != 0 {
		t.Fatalf("begin 失敗: %d %s / %s", code, &stdout, &stderr)
	}

	if err := os.WriteFile(filepath.Join(dir, "one.txt"), []byte("pending\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "two.txt"), []byte(secretContent+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	runGit("add", "--", "two.txt")
	runGit("-c", "user.name=workscope-test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgsign=false", "commit", "-qm", secretMessage)
	headAfter := runGit("rev-parse", "--verify", "HEAD")
	if headBefore == headAfter {
		t.Fatal("HEADが変わっていません")
	}

	protected := map[string][]byte{}
	for _, name := range []string{"one.txt", "two.txt", ".git/HEAD", ".git/index", ".git/config", ".workscope/" + baseline.RecordName("resume")} {
		data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(name)))
		if err != nil {
			t.Fatal(err)
		}
		protected[name] = data
	}

	wantDetails := "開始時のHEAD: " + headBefore + "\n  照合時のHEAD: " + headAfter

	for _, command := range []struct {
		name string
		args []string
	}{
		{"check", []string{"check", "--task", "resume", "--no-progress"}},
		{"extend", []string{"begin", "--task", "resume", "--extend", "--allow", "two.txt", "--reason", "追加確認", "--no-progress"}},
	} {
		for _, format := range []string{"", "--json", "--json-summary"} {
			for _, verbose := range []bool{false, true} {
				t.Run(command.name+"/"+format+"/verbose="+boolText(verbose), func(t *testing.T) {
					args := append([]string(nil), command.args...)
					if format != "" {
						args = append(args, format)
					}
					if verbose {
						args = append(args, "--verbose")
					}
					var out, errOut bytes.Buffer
					code := cli.RunIn(dir, args, &out, &errOut)
					if code != 2 {
						t.Fatalf("終了コード = %d、期待値 = 2: %s / %s", code, &out, &errOut)
					}
					combined := out.String() + "\n" + errOut.String()
					for _, secret := range []string{secretBranch, secretMessage, secretRemote, secretContent} {
						if strings.Contains(combined, secret) {
							t.Fatalf("出力に不要な情報 %q が含まれました: %s", secret, combined)
						}
					}
					if format == "" {
						if !strings.HasSuffix(errOut.String(), expectedUnknownExitDiagnostic) {
							t.Fatalf("終了コード2の案内がありません: %s", &errOut)
						}
						target := out.String()
						if command.name == "extend" {
							target = errOut.String()
						}
						if !strings.Contains(target, "--verbose") {
							t.Fatalf("通常表示に --verbose への案内がありません: %s", target)
						}
						if verbose {
							if !strings.Contains(target, "開始時のHEAD: "+headBefore) || !strings.Contains(target, "照合時のHEAD: "+headAfter) {
								t.Fatalf("通常表示の詳細に両HEADがありません: %s", target)
							}
						} else {
							if strings.Contains(combined, headBefore) || strings.Contains(combined, headAfter) || strings.Contains(target, "開始時のHEAD:") {
								t.Fatalf("--verbose なしでHEADが出力されました: %s", combined)
							}
						}
					} else {
						if !validCommandStderr(errOut.String(), 2) {
							t.Fatalf("標準エラーが不正です: %s", &errOut)
						}
						var payload map[string]any
						decoder := json.NewDecoder(&out)
						if err := decoder.Decode(&payload); err != nil {
							t.Fatalf("JSON解析失敗: %v / %s", err, &out)
						}
						if err := decoder.Decode(new(any)); err != io.EOF {
							t.Fatalf("JSONが1件ではありません: %v", err)
						}
						if payload["status"] != "unknown" {
							t.Fatalf("status = %v、期待値 = unknown", payload["status"])
						}
						coverage, ok := payload["coverage"].(map[string]any)
						if !ok || coverage["complete"] != false {
							t.Fatalf("coverage.complete が false ではありません: %v", payload["coverage"])
						}
						issues, ok := payload["issues"].([]any)
						if !ok || len(issues) != 1 {
							t.Fatalf("issues が不正です: %v", payload["issues"])
						}
						issue, ok := issues[0].(map[string]any)
						if !ok || issue["code"] != "head_changed" {
							t.Fatalf("head_changed ではありません: %v", issues[0])
						}
						details, hasDetails := issue["details"]
						if hasDetails != verbose {
							t.Fatalf("details有無 = %t、期待値 = %t: %v", hasDetails, verbose, issue)
						}
						if verbose {
							if details != wantDetails {
								t.Fatalf("issues[0].details = %q、期待値 = %q", details, wantDetails)
							}
						} else if strings.Contains(combined, headBefore) || strings.Contains(combined, headAfter) {
							t.Fatalf("--verbose なしのJSONにHEADが含まれました: %s", combined)
						}
						if format == "--json-summary" {
							counts, ok := payload["counts"].(map[string]any)
							if !ok || counts["changes_since_begin"] != nil || counts["index_changes"] != nil || counts["out_of_scope_changes"] != nil {
								t.Fatalf("不完全な照合の総件数がnullではありません: %v", payload["counts"])
							}
						}
					}
					for name, before := range protected {
						after, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(name)))
						if err != nil || !bytes.Equal(before, after) {
							t.Fatalf("状態が変化しました: %s %v", name, err)
						}
					}
				})
			}
		}
	}
}

func TestCLIHeadChangedFromUnbornRepo(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	runGit := func(args ...string) string {
		t.Helper()
		output, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v 失敗: %v %s", args, err, output)
		}
		return strings.TrimSpace(string(output))
	}
	runGit("init", "-q", "--template="+t.TempDir())
	runGit("config", "core.autocrlf", "false")
	runGit("config", "core.hooksPath", t.TempDir())
	if err := os.WriteFile(filepath.Join(dir, "one.txt"), []byte("initial\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if code := cli.RunIn(dir, []string{"begin", "--allow", "one.txt", "--no-progress"}, &stdout, &stderr); code != 0 {
		t.Fatalf("初回コミット前の begin 失敗: %d %s / %s", code, &stdout, &stderr)
	}
	runGit("add", "one.txt")
	runGit("-c", "user.name=workscope-test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgsign=false", "commit", "-qm", "initial")
	headAfter := runGit("rev-parse", "--verify", "HEAD")

	stdout.Reset()
	stderr.Reset()
	code := cli.RunIn(dir, []string{"check", "--json-summary", "--verbose", "--no-progress"}, &stdout, &stderr)
	if code != 2 || !validCommandStderr(stderr.String(), 2) {
		t.Fatalf("終了コードまたは標準エラーが不正: %d %s / %s", code, &stdout, &stderr)
	}
	var payload struct {
		Status string           `json:"status"`
		Issues []baseline.Issue `json:"issues"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	wantDetails := "開始時のHEAD: 初回コミット前（HEAD未作成）\n  照合時のHEAD: " + headAfter
	if payload.Status != "unknown" || len(payload.Issues) != 1 || payload.Issues[0].Code != "head_changed" || payload.Issues[0].Details != wantDetails {
		t.Fatalf("初回コミット前からの変化詳細が不正: %+v", payload)
	}
}

func TestHelpMentionsHeadChangedVerboseDetails(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("PATH", t.TempDir())
	for _, tc := range []struct {
		args []string
		want []string
	}{
		{[]string{"check", "--help"}, []string{"--verbose", "開始時と照合時の完全なコミットID", "初回コミット前や未取得は区別"}},
		{[]string{"begin", "--help"}, []string{"--verbose", "開始時と照合時の完全なコミットID"}},
	} {
		var stdout, stderr bytes.Buffer
		if code := cli.Run(tc.args, &stdout, &stderr); code != 0 || stderr.Len() != 0 {
			t.Fatalf("%v 失敗: %d %s", tc.args, code, &stderr)
		}
		for _, want := range tc.want {
			if !strings.Contains(stdout.String(), want) {
				t.Errorf("%v のヘルプに %q がありません", tc.args, want)
			}
		}
	}
}

func boolText(v bool) string {
	if v {
		return "true"
	}
	return "false"
}
