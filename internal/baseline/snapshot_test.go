package baseline

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

func TestWalkBatchesCheckIgnoreByDepthAndSkipsTrackedFiles(t *testing.T) {
	t.Parallel()
	dir := repo(t)
	write(t, dir, ".gitignore", "ignored_dir/\n*.tmp\n")
	write(t, dir, "ignored_dir/secret.txt", "無視されたディレクトリ配下")
	// 多数のサブディレクトリを作成し、そのうち一部だけに未追跡ファイルやネストした .gitignore を置く。
	for i := 0; i < 12; i++ {
		sub := fmt.Sprintf("pkg/%02d", i)
		write(t, dir, sub+"/tracked.txt", fmt.Sprintf("tracked-%d", i))
	}
	write(t, dir, "pkg/03/.gitignore", "local.log\n!keep.tmp\n")
	testGit(t, dir, "add", ".gitignore", "pkg")
	commit(t, dir)

	// 未追跡ファイルと無視ファイルを混在させる。
	write(t, dir, "pkg/03/local.log", "ネストしたgitignoreで無視")
	write(t, dir, "pkg/03/keep.tmp", "否定ルールで追跡対象")
	write(t, dir, "pkg/05/untracked.txt", "未追跡")
	write(t, dir, "pkg/05/skip.tmp", "ルートのgitignoreで無視")

	checkIgnoreCalls := map[int]int{}
	prevStage := ""
	observer := Observer(func(p Progress) {
		if p.Stage == "Git待ち: git check-ignore --no-index -z --stdin" && prevStage != p.Stage {
			checkIgnoreCalls[p.Pass]++
		}
		prevStage = p.Stage
	})

	result, code := Begin(dir, []string{"pkg"}, false, "", observer)
	if code != 0 || !result.Coverage.Complete {
		t.Fatalf("begin に失敗しました: code=%d result=%+v", code, result)
	}

	// 純Go評価により通常構成では check-ignore サブプロセスを起動しない（0回）。
	for _, pass := range []int{1, 2} {
		if checkIgnoreCalls[pass] != 0 {
			t.Fatalf("パス %d で不要な check-ignore が起動しました: got=%d (want 0)", pass, checkIgnoreCalls[pass])
		}
	}

	// POSIX文字クラス等で git check-ignore へフォールバックした場合も、
	// 深さごとのバッチ実行（1パスあたり 1..3 回）を維持することを確認する。
	write(t, dir, ".gitignore", "ignored_dir/\n*.tmp\n[[:digit:]]_fallback.ign\n")
	checkIgnoreCalls = map[int]int{}
	prevStage = ""
	if result, code := Begin(dir, []string{"pkg"}, true, "", observer); code != 0 || !result.Coverage.Complete {
		t.Fatalf("フォールバック begin に失敗しました: code=%d result=%+v", code, result)
	}
	for _, pass := range []int{1, 2} {
		if checkIgnoreCalls[pass] == 0 || checkIgnoreCalls[pass] > 3 {
			t.Fatalf("フォールバック時のパス %d の check-ignore 起動回数が想定外です: got=%d (want 1..3)", pass, checkIgnoreCalls[pass])
		}
	}

	record, _ := readRecord(t, dir)
	recorded := map[string]bool{}
	for _, entry := range record.Files {
		recorded[entry.Path] = true
	}
	for _, want := range []string{"pkg/00/tracked.txt", "pkg/03/keep.tmp", "pkg/05/untracked.txt"} {
		if !recorded[want] {
			t.Fatalf("記録されるべきパスがありません: %s", want)
		}
	}
	for _, unwanted := range []string{"ignored_dir/secret.txt", "pkg/03/local.log", "pkg/05/skip.tmp"} {
		if recorded[unwanted] {
			t.Fatalf("無視されるべきパスが記録されました: %s", unwanted)
		}
	}
}

func TestWalkSkipsCheckIgnoreForTrackedOnlyLeafDirectories(t *testing.T) {
	t.Parallel()
	dir := repo(t)
	for i := 0; i < 6; i++ {
		write(t, dir, fmt.Sprintf("d%d/a.txt", i), "tracked")
	}
	testGit(t, dir, "add", ".")
	commit(t, dir)

	checkIgnoreCalls := map[int]int{}
	prevStage := ""
	observer := Observer(func(p Progress) {
		if strings.HasPrefix(p.Stage, "Git待ち: git check-ignore") && prevStage != p.Stage {
			checkIgnoreCalls[p.Pass]++
		}
		prevStage = p.Stage
	})

	result, code := Begin(dir, []string{"d0"}, false, "", observer)
	if code != 0 || !result.Coverage.Complete {
		t.Fatalf("begin に失敗しました: code=%d result=%+v", code, result)
	}

	// 純Go評価により通常構成では check-ignore サブプロセスを起動しない（0回）。
	for _, pass := range []int{1, 2} {
		if checkIgnoreCalls[pass] != 0 {
			t.Fatalf("パス %d で不要な check-ignore が起動しました: got=%d want=0 (dir=%s)", pass, checkIgnoreCalls[pass], filepath.Base(dir))
		}
	}

	// フォールバック時でもルート直下の d0..d5 の判定の1回だけで済み、葉ディレクトリでは起動しない。
	write(t, dir, ".gitignore", "[[:digit:]]_fallback.ign\n")
	testGit(t, dir, "add", ".gitignore")
	commit(t, dir)
	checkIgnoreCalls = map[int]int{}
	prevStage = ""
	if result, code := Begin(dir, []string{"d0"}, true, "", observer); code != 0 || !result.Coverage.Complete {
		t.Fatalf("フォールバック begin に失敗しました: code=%d result=%+v", code, result)
	}
	for _, pass := range []int{1, 2} {
		if checkIgnoreCalls[pass] != 1 {
			t.Fatalf("フォールバック時のパス %d の check-ignore 起動回数が想定外です: got=%d want=1 (dir=%s)", pass, checkIgnoreCalls[pass], filepath.Base(dir))
		}
	}
}

func TestPersistentCheckIgnoreHandlesEscapedBangAndLargeBatches(t *testing.T) {
	t.Parallel()
	dir := repo(t)
	write(t, dir, ".gitignore", "*.tmp\n!keep.tmp\n\\!bang.txt\nignored_dir/\n")
	write(t, dir, "ignored_dir/secret.txt", "無視対象")
	write(t, dir, "sub/tracked.txt", "追跡済み")
	testGit(t, dir, "add", ".gitignore", "sub/tracked.txt")
	commit(t, dir)

	// エスケープされた ! と否定ルール、およびパイプバッファを超える件数の未追跡・無視候補を混在させる。
	write(t, dir, "!bang.txt", "エスケープされた感嘆符で無視")
	write(t, dir, "sub/!bang.txt", "サブディレクトリでも無視")
	write(t, dir, "keep.tmp", "否定ルールで追跡対象")
	write(t, dir, "skip.tmp", "無視対象")
	for i := 0; i < 300; i++ {
		write(t, dir, fmt.Sprintf("sub/noise_%03d.tmp", i), "大量無視候補")
	}
	write(t, dir, "sub/visible.txt", "大量バッチ内の有効ファイル")

	result, code := Begin(dir, []string{"sub"}, false, "")
	if code != 0 || !result.Coverage.Complete {
		t.Fatalf("begin に失敗しました: code=%d result=%+v", code, result)
	}
	record, _ := readRecord(t, dir)
	recorded := map[string]bool{}
	for _, entry := range record.Files {
		recorded[entry.Path] = true
	}
	for _, want := range []string{"keep.tmp", "sub/tracked.txt", "sub/visible.txt"} {
		if !recorded[want] {
			t.Fatalf("記録されるべきパスがありません: %s", want)
		}
	}
	for _, unwanted := range []string{"!bang.txt", "sub/!bang.txt", "skip.tmp", "ignored_dir/secret.txt", "sub/noise_000.tmp", "sub/noise_299.tmp"} {
		if recorded[unwanted] {
			t.Fatalf("無視されるべきパスが記録されました: %s", unwanted)
		}
	}
	checked, checkCode := Check(dir, "")
	if checkCode != 0 || checked.Status != "within_scope" || !checked.Coverage.Complete {
		t.Fatalf("check に失敗しました: code=%d result=%+v", checkCode, checked)
	}
}

func TestReadStateCacheDetectsTamperedSiblingRecord(t *testing.T) {
	t.Parallel()
	dir := repo(t)
	write(t, dir, "a.txt", "alpha")
	testGit(t, dir, "add", "a.txt")
	commit(t, dir)

	for i := 0; i < 6; i++ {
		task := fmt.Sprintf("task-%02d", i)
		res, code := Begin(dir, []string{"a.txt"}, false, task)
		if code != 0 {
			t.Fatalf("タスク %s の begin 失敗: %+v", task, res)
		}
	}
	r, err := openRepository(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer r.fs.Close()

	state, err := r.existingWithCache("task-00", nil)
	if err != nil || state.data == nil || len(state.verified) != 6 {
		t.Fatalf("初回読み込みに失敗: len=%d err=%v", len(state.verified), err)
	}
	// 変更がなければキャッシュ経由で同じバイト列を確認できる。
	confirmed, err := r.existingWithCache("task-00", state.verified)
	if err != nil || string(confirmed.data) != string(state.data) {
		t.Fatalf("無変更時の再確認に失敗: err=%v", err)
	}
	// 別タスクの記録が破損した場合はキャッシュに騙されず foreign_state を返す。
	otherPath := filepath.Join(".workscope", RecordName("task-03"))
	write(t, dir, otherPath, "{broken json")
	if _, err := r.existingWithCache("task-00", state.verified); err == nil {
		t.Fatal("破損した別タスク記録を見落としました")
	}
}
