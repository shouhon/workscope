package baseline

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPureIgnoreMatcherParityWithGitCheckIgnore(t *testing.T) {
	t.Parallel()
	dir := repo(t)
	write(t, dir, ".gitignore", ""+
		"# comment\n"+
		"*.log\n"+
		"!keep.log\n"+
		"/root-only.txt\n"+
		"build/\n"+
		"!build/cannot-reinclude.txt\n"+
		"**/deep.tmp\n"+
		"a/**/z.txt\n"+
		"sub/**\n"+
		"file-[0-9].dat\n"+
		"\\!bang.txt\n"+
		"\\#hash.txt\n"+
		"trailing\\ \n"+
		"spaces   \n")
	write(t, dir, "nested/.gitignore", "*.txt\n!ok.txt\n/only-here.md\n")
	if err := os.WriteFile(filepath.Join(dir, ".git", "info", "exclude"), []byte("*.excluded\n"), 0600); err != nil {
		t.Fatal(err)
	}
	// 実体も一部作成して git check-ignore --no-index と同条件で比較する。
	write(t, dir, "nested/ok.txt", "ok")
	write(t, dir, "nested/ng.txt", "ng")
	write(t, dir, "build/cannot-reinclude.txt", "x")

	r, err := openRepository(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer r.fs.Close()

	pure := r.newPureIgnoreMatcher()
	if pure.unsupported {
		t.Fatal("通常構成で pureIgnoreMatcher が unsupported になりました")
	}

	queries := []string{
		"a.log",
		"dir/a.log",
		"keep.log",
		"dir/keep.log",
		"root-only.txt",
		"sub2/root-only.txt",
		"build/",
		"build",
		"build/cannot-reinclude.txt",
		"deep.tmp",
		"x/y/deep.tmp",
		"a/z.txt",
		"a/b/c/z.txt",
		"sub/",
		"sub/x.txt",
		"sub/x/y.txt",
		"file-5.dat",
		"file-a.dat",
		"!bang.txt",
		"#hash.txt",
		"trailing ",
		"spaces",
		"nested/ok.txt",
		"nested/ng.txt",
		"nested/only-here.md",
		"nested/child/only-here.md",
		"foo.excluded",
		"nested/foo.excluded",
	}

	// git check-ignore 側の正解を取得する。
	gitOnly := &ignoreChecker{
		repo: r,
		args: []string{"check-ignore", "--no-index", "-v", "-n", "-z", "--stdin"},
	}
	want, err := gitOnly.check(queries)
	if err != nil {
		t.Fatalf("git check-ignore 失敗: %v", err)
	}
	if err := gitOnly.close(); err != nil {
		t.Fatalf("git check-ignore close 失敗: %v", err)
	}

	for _, q := range queries {
		got, ok := pure.matchQuery(q, true)
		if !ok {
			t.Fatalf("クエリ %q でフォールバックが発生しました", q)
		}
		if got != want[q] {
			t.Errorf("クエリ %q 不一致: pure=%t git=%t", q, got, want[q])
		}
	}
}

func TestPureIgnoreMatcherFallsBackOnPOSIXClass(t *testing.T) {
	t.Parallel()
	dir := repo(t)
	write(t, dir, ".gitignore", "[[:digit:]].txt\n")
	r, err := openRepository(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer r.fs.Close()

	checker := r.newIgnoreChecker()
	defer checker.close()
	res, err := checker.check([]string{"5.txt", "a.txt"})
	if err != nil {
		t.Fatalf("フォールバック失敗: %v", err)
	}
	if !res["5.txt"] || res["a.txt"] {
		t.Fatalf("POSIX文字クラスの判定結果が不正: %+v", res)
	}
	if !checker.used {
		t.Fatal("POSIX文字クラスで git check-ignore へフォールバックしませんでした")
	}
}
