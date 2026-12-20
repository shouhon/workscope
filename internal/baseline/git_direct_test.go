package baseline

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestGitDirectParityNormalWorktreePackedRefsAndIndexVersions(t *testing.T) {
	t.Parallel()
	dir := repo(t)
	write(t, dir, "a/alpha.txt", "alpha")
	write(t, dir, "a/alpha-2.txt", "alpha2")
	write(t, dir, "b/日本語.txt", "日本語")
	testGit(t, dir, "add", ".")
	commit(t, dir)

	checkParity := func(t *testing.T, workdir string, expectDirectIndex bool) {
		t.Helper()
		r, err := openRepository(workdir)
		if err != nil {
			t.Fatalf("openRepository 失敗: %v", err)
		}
		defer r.fs.Close()

		directHead, headOK := readHeadDirect(r.gitDir, r.commonDir)
		gitHead, err := r.headGit()
		if err != nil {
			t.Fatalf("headGit 失敗: %v", err)
		}
		if !headOK || directHead != gitHead {
			t.Fatalf("HEAD 不一致: ok=%t direct=%q git=%q", headOK, directHead, gitHead)
		}

		directIdx, idxOK := r.readIndexDirect()
		gitIdx, err := r.indexGit()
		if err != nil {
			t.Fatalf("indexGit 失敗: %v", err)
		}
		if idxOK != expectDirectIndex {
			t.Fatalf("readIndexDirect ok=%t、期待=%t", idxOK, expectDirectIndex)
		}
		if expectDirectIndex && !reflect.DeepEqual(directIdx, gitIdx) {
			t.Fatalf("インデックス不一致:\n direct=%+v\n git=%+v", directIdx, gitIdx)
		}
		// 2回目の読取はキャッシュ経由でも一致すること。
		if expectDirectIndex {
			directIdx2, idxOK2 := r.readIndexDirect()
			if !idxOK2 || !reflect.DeepEqual(directIdx2, gitIdx) {
				t.Fatalf("キャッシュ経由のインデックス不一致")
			}
		}
	}

	t.Run("通常リポジトリ_v2", func(t *testing.T) {
		checkParity(t, dir, true)
	})

	t.Run("packed-refs", func(t *testing.T) {
		testGit(t, dir, "pack-refs", "--all")
		checkParity(t, dir, true)
	})

	t.Run("インデックスv4", func(t *testing.T) {
		testGit(t, dir, "update-index", "--index-version", "4")
		checkParity(t, dir, true)
		testGit(t, dir, "update-index", "--index-version", "2")
	})

	t.Run("worktree", func(t *testing.T) {
		wt := filepath.Join(t.TempDir(), "wt")
		testGit(t, dir, "worktree", "add", "-b", "wt-branch", wt)
		checkParity(t, wt, true)
	})

	t.Run("detached_HEAD", func(t *testing.T) {
		testGit(t, dir, "checkout", "--detach", "HEAD")
		checkParity(t, dir, true)
	})

	t.Run("split-indexはGitへフォールバック", func(t *testing.T) {
		testGit(t, dir, "update-index", "--split-index")
		checkParity(t, dir, false)
		// 通常の index() 経路はフォールバックして正しく取得できる。
		r, err := openRepository(dir)
		if err != nil {
			t.Fatal(err)
		}
		defer r.fs.Close()
		got, err := r.index()
		if err != nil || len(got) == 0 {
			t.Fatalf("split-index フォールバック失敗: err=%v len=%d", err, len(got))
		}
	})
}

func TestGitDirectFallsBackOnCorruptIndexAndUnbornHead(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	testGit(t, dir, "init", "-q")
	r, err := openRepository(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer r.fs.Close()

	// 初回コミット前は direct HEAD が false になり、head() が空文字へフォールバックする。
	if _, ok := readHeadDirect(r.gitDir, r.commonDir); ok {
		t.Fatal("初回コミット前で direct HEAD が成功しました")
	}
	if head, err := r.head(); err != nil || head != "" {
		t.Fatalf("初回コミット前の head() が不正: head=%q err=%v", head, err)
	}

	// チェックサム破損インデックスは direct 解析が拒否する。
	if _, ok := parseGitIndexBinary([]byte("DIRC\x00\x00\x00\x02\x00\x00\x00\x00" + "01234567890123456789")); ok {
		t.Fatal("破損チェックサムのインデックスを受理しました")
	}

	// 破損した .git/index を置いても headAndIndex は Git フォールバックで失敗を返す。
	if err := os.WriteFile(filepath.Join(r.gitDir, "index"), []byte("corrupt"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, ok := r.readIndexDirect(); ok {
		t.Fatal("破損インデックスで direct が成功しました")
	}
	if _, err := r.index(); err == nil {
		t.Fatal("破損インデックスで index() が成功しました")
	}
}
