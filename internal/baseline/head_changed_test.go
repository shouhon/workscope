package baseline

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFormatDiagnosticHeadAndDetails(t *testing.T) {
	t.Parallel()
	sha1 := strings.Repeat("a", 40)
	sha256 := strings.Repeat("0123456789abcdef", 4)
	cases := []struct {
		name  string
		input string
		want  string
	}{
		{"初回コミット前", "", "初回コミット前（HEAD未作成）"},
		{"SHA-1完全ID", sha1, sha1},
		{"SHA-256完全ID", sha256, sha256},
		{"短縮IDは推測せず未取得", "1234567", "未取得"},
		{"大文字混じりは未取得", strings.ToUpper(sha1), "未取得"},
		{"ブランチ名や不明文字は未取得", "refs/heads/secret-branch", "未取得"},
		{"エラー文は未取得", "fatal: ambiguous argument 'HEAD'", "未取得"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := formatDiagnosticHead(tc.input); got != tc.want {
				t.Fatalf("formatDiagnosticHead(%q) = %q、期待値 = %q", tc.input, got, tc.want)
			}
		})
	}
	details := headChangedDetails("", sha1)
	wantDetails := "開始時のHEAD: 初回コミット前（HEAD未作成）\n  照合時のHEAD: " + sha1
	if details != wantDetails {
		t.Fatalf("headChangedDetails = %q、期待値 = %q", details, wantDetails)
	}
}

func TestCheckHeadChangedDetailsAndUnbornTransitions(t *testing.T) {
	t.Parallel()
	const (
		secretBranch  = "secret-branch-24"
		secretOrphan  = "secret-orphan-24"
		secretMessage = "secret-commit-body-24"
		secretRemote  = "https://example.invalid/secret-org-24/repo.git"
		secretContent = "secret-file-content-24"
	)

	assertNoLeaks := func(t *testing.T, issue Issue) {
		t.Helper()
		combined := issue.Message + "\n" + issue.Details
		for _, secret := range []string{secretBranch, secretOrphan, secretMessage, secretRemote, secretContent} {
			if strings.Contains(combined, secret) {
				t.Fatalf("診断に不要な情報 %q が含まれました: %s", secret, combined)
			}
		}
	}

	t.Run("コミット済みから別ファイルのコミットへ進んだ場合", func(t *testing.T) {
		dir := t.TempDir()
		testGit(t, dir, "init", "-q", "--initial-branch="+secretBranch)
		testGit(t, dir, "config", "core.autocrlf", "false")
		testGit(t, dir, "remote", "add", "origin", secretRemote)
		write(t, dir, ".gitignore", "/.workscope/\n")
		write(t, dir, "one.txt", "initial-one\n")
		write(t, dir, "two.txt", "initial-two\n")
		testGit(t, dir, "add", ".")
		testGit(t, dir, "-c", "user.name=workscope-test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgsign=false", "commit", "-qm", "initial")

		if result, code := Begin(dir, []string{"one.txt"}, false, "resume"); code != 0 || result.Status != "recorded" {
			t.Fatalf("開始記録失敗: %d %+v", code, result)
		}
		recordPath := filepath.Join(dir, stateName, RecordName("resume"))
		recordBefore, err := os.ReadFile(recordPath)
		if err != nil {
			t.Fatal(err)
		}
		headBefore := strings.TrimSpace(string(testGit(t, dir, "rev-parse", "--verify", "HEAD")))

		write(t, dir, "one.txt", "pending\n")
		write(t, dir, "two.txt", secretContent+"\n")
		testGit(t, dir, "add", "--", "two.txt")
		testGit(t, dir, "-c", "user.name=workscope-test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgsign=false", "commit", "-qm", secretMessage)
		headAfter := strings.TrimSpace(string(testGit(t, dir, "rev-parse", "--verify", "HEAD")))
		if headBefore == headAfter {
			t.Fatal("HEADが変わっていません")
		}
		indexBefore, err := os.ReadFile(filepath.Join(dir, ".git", "index"))
		if err != nil {
			t.Fatal(err)
		}
		configBefore, err := os.ReadFile(filepath.Join(dir, ".git", "config"))
		if err != nil {
			t.Fatal(err)
		}

		result, code := Check(dir, "resume")
		requireFailure(t, result, code, "head_changed")
		if code != 2 || result.Status != "unknown" || result.Coverage.Complete {
			t.Fatalf("HEAD変更の判定が不正: %d %+v", code, result)
		}
		issue := result.Issues[0]
		wantDetails := "開始時のHEAD: " + headBefore + "\n  照合時のHEAD: " + headAfter
		if issue.Details != wantDetails {
			t.Fatalf("head_changed の詳細が不正: got=%q want=%q", issue.Details, wantDetails)
		}
		assertNoLeaks(t, issue)

		// 開始記録・インデックス・Git設定が変わっていないことを確認する。
		if after, err := os.ReadFile(recordPath); err != nil || !bytes.Equal(recordBefore, after) {
			t.Fatalf("照合が開始記録を変更しました: %v", err)
		}
		if after, err := os.ReadFile(filepath.Join(dir, ".git", "index")); err != nil || !bytes.Equal(indexBefore, after) {
			t.Fatalf("照合がインデックスを変更しました: %v", err)
		}
		if after, err := os.ReadFile(filepath.Join(dir, ".git", "config")); err != nil || !bytes.Equal(configBefore, after) {
			t.Fatalf("照合がGit設定を変更しました: %v", err)
		}
	})

	t.Run("初回コミット前から初回コミット後への変化", func(t *testing.T) {
		dir := t.TempDir()
		testGit(t, dir, "init", "-q", "--initial-branch="+secretBranch)
		testGit(t, dir, "config", "core.autocrlf", "false")
		write(t, dir, "one.txt", "initial\n")
		if result, code := Begin(dir, []string{"one.txt"}, false, ""); code != 0 {
			t.Fatalf("開始記録失敗: %d %+v", code, result)
		}
		testGit(t, dir, "add", "one.txt")
		testGit(t, dir, "-c", "user.name=workscope-test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgsign=false", "commit", "-qm", secretMessage)
		headAfter := strings.TrimSpace(string(testGit(t, dir, "rev-parse", "--verify", "HEAD")))

		result, code := Check(dir, "")
		requireFailure(t, result, code, "head_changed")
		if code != 2 || result.Status != "unknown" || result.Coverage.Complete {
			t.Fatalf("初回コミット後の判定が不正: %d %+v", code, result)
		}
		wantDetails := "開始時のHEAD: 初回コミット前（HEAD未作成）\n  照合時のHEAD: " + headAfter
		if result.Issues[0].Details != wantDetails {
			t.Fatalf("初回コミット前の詳細が不正: got=%q want=%q", result.Issues[0].Details, wantDetails)
		}
		assertNoLeaks(t, result.Issues[0])
	})

	t.Run("コミット済みから初回コミット前ブランチへの切替", func(t *testing.T) {
		dir := repo(t)
		headBefore := strings.TrimSpace(string(testGit(t, dir, "rev-parse", "--verify", "HEAD")))
		if result, code := Begin(dir, []string{"tracked.txt"}, false, ""); code != 0 {
			t.Fatalf("開始記録失敗: %d %+v", code, result)
		}
		testGit(t, dir, "checkout", "-q", "--orphan", secretOrphan)

		result, code := Check(dir, "")
		requireFailure(t, result, code, "head_changed")
		if code != 2 || result.Status != "unknown" || result.Coverage.Complete {
			t.Fatalf("未作成HEADへの切替の判定が不正: %d %+v", code, result)
		}
		wantDetails := "開始時のHEAD: " + headBefore + "\n  照合時のHEAD: 初回コミット前（HEAD未作成）"
		if result.Issues[0].Details != wantDetails {
			t.Fatalf("未作成HEADへの切替の詳細が不正: got=%q want=%q", result.Issues[0].Details, wantDetails)
		}
		assertNoLeaks(t, result.Issues[0])
	})
}

func TestExtendHeadChangedIncludesDetails(t *testing.T) {
	t.Parallel()
	dir := extensionRepo(t)
	testGit(t, dir, "remote", "add", "origin", "https://example.invalid/secret-extend/repo.git")
	if result, code := Begin(dir, []string{"tracked.txt"}, false, ""); code != 0 {
		t.Fatalf("準備失敗: %d %+v", code, result)
	}
	before := taskData(t, dir, "")
	headBefore := strings.TrimSpace(string(testGit(t, dir, "rev-parse", "--verify", "HEAD")))
	write(t, dir, "tracked.txt", "新しいコミット")
	testGit(t, dir, "add", "tracked.txt")
	testGit(t, dir, "-c", "user.name=workscope-test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgsign=false", "commit", "-qm", "secret-extend-commit")
	headAfter := strings.TrimSpace(string(testGit(t, dir, "rev-parse", "--verify", "HEAD")))

	result, code := BeginWithOptions(dir, []string{"second.txt"}, false, "", Options{Extend: true, Reason: "追加"})
	requireFailure(t, result, code, "head_changed")
	if code != 2 || result.Status != "unknown" || result.Coverage.Complete {
		t.Fatalf("extend のHEAD変更判定が不正: %d %+v", code, result)
	}
	wantDetails := "開始時のHEAD: " + headBefore + "\n  照合時のHEAD: " + headAfter
	if result.Issues[0].Details != wantDetails {
		t.Fatalf("extend のhead_changed詳細が不正: got=%q want=%q", result.Issues[0].Details, wantDetails)
	}
	if strings.Contains(result.Issues[0].Message+result.Issues[0].Details, "secret-extend") {
		t.Fatalf("extend の診断に不要な情報が漏れました: %+v", result.Issues[0])
	}
	if !bytes.Equal(before, taskData(t, dir, "")) {
		t.Fatal("extend のHEAD変更失敗で開始記録が書き換わりました")
	}
}
