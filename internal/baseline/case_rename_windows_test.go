package baseline

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestWindowsUntrackedCaseOnlyRenameDetected(t *testing.T) {
	t.Parallel()
	t.Run("範囲外の未追跡ファイル改名はout_of_scope", func(t *testing.T) {
		dir := repo(t)
		write(t, dir, "src/Widget.ts", "export const id = 1\n")
		beginForCheck(t, dir, "other.md")

		if err := os.Rename(filepath.Join(dir, "src", "Widget.ts"), filepath.Join(dir, "src", "widget.ts")); err != nil {
			t.Fatal(err)
		}
		result, code := Check(dir, "")
		if code != 1 || result.Status != "out_of_scope" || !result.Coverage.Complete || len(result.Issues) != 0 {
			t.Fatalf("未追跡の大小文字改名を範囲外として検出できません: code=%d result=%+v", code, result)
		}
		if len(result.ChangesSinceBegin) != 2 || len(result.OutOfScopeChanges) != 2 {
			t.Fatalf("削除と追加の2件になりません: %+v", result)
		}
		if result.ChangesSinceBegin[0].Path != "src/Widget.ts" || result.ChangesSinceBegin[0].Kind != "deleted" || result.ChangesSinceBegin[0].WithinScope ||
			result.ChangesSinceBegin[1].Path != "src/widget.ts" || result.ChangesSinceBegin[1].Kind != "added" || result.ChangesSinceBegin[1].WithinScope {
			t.Fatalf("改名の差分内容が不正です: %+v", result.ChangesSinceBegin)
		}
		if result.ChangesSinceBegin[0].BeforeSHA256 == "" || result.ChangesSinceBegin[0].BeforeSHA256 != result.ChangesSinceBegin[1].AfterSHA256 {
			t.Fatalf("改名前後のハッシュが一致しません: %+v", result.ChangesSinceBegin)
		}

		// 改名に加えて内容も編集した場合、旧名のmodifiedではなく削除と追加（新ハッシュ）になる。
		write(t, dir, "src/widget.ts", "export const id = 2\n")
		edited, editCode := Check(dir, "")
		if editCode != 1 || edited.Status != "out_of_scope" || len(edited.ChangesSinceBegin) != 2 {
			t.Fatalf("改名後の編集を正しく検出できません: code=%d result=%+v", editCode, edited)
		}
		if edited.ChangesSinceBegin[0].Path != "src/Widget.ts" || edited.ChangesSinceBegin[0].Kind != "deleted" ||
			edited.ChangesSinceBegin[1].Path != "src/widget.ts" || edited.ChangesSinceBegin[1].Kind != "added" ||
			edited.ChangesSinceBegin[0].BeforeSHA256 == edited.ChangesSinceBegin[1].AfterSHA256 {
			t.Fatalf("改名と内容編集の差分が不正です: %+v", edited.ChangesSinceBegin)
		}
	})

	t.Run("範囲内の未追跡ファイル改名はwithin_scopeで変更一覧に残る", func(t *testing.T) {
		dir := repo(t)
		write(t, dir, "src/Widget.ts", "export const id = 1\n")
		beginForCheck(t, dir, "src")

		if err := os.Rename(filepath.Join(dir, "src", "Widget.ts"), filepath.Join(dir, "src", "widget.ts")); err != nil {
			t.Fatal(err)
		}
		result, code := Check(dir, "")
		if code != 0 || result.Status != "within_scope" || !result.Coverage.Complete || len(result.OutOfScopeChanges) != 0 {
			t.Fatalf("範囲内の大小文字改名がwithin_scopeになりません: code=%d result=%+v", code, result)
		}
		if len(result.ChangesSinceBegin) != 2 ||
			result.ChangesSinceBegin[0].Path != "src/Widget.ts" || result.ChangesSinceBegin[0].Kind != "deleted" || !result.ChangesSinceBegin[0].WithinScope ||
			result.ChangesSinceBegin[1].Path != "src/widget.ts" || result.ChangesSinceBegin[1].Kind != "added" || !result.ChangesSinceBegin[1].WithinScope {
			t.Fatalf("範囲内の改名一覧が不正です: %+v", result.ChangesSinceBegin)
		}
	})

	t.Run("実名不変ならallowの大小文字違いだけで変更を作らない", func(t *testing.T) {
		dir := repo(t)
		write(t, dir, "src/Widget.ts", "export const id = 1\n")
		record := beginForCheck(t, dir, "SRC/WIDGET.TS")
		if !reflect.DeepEqual(record.Allow, []Allowed{{Path: "src/Widget.ts", Kind: "file"}}) {
			t.Fatalf("許容パスが実名に正規化されていません: %+v", record.Allow)
		}
		result, code := Check(dir, "")
		if code != 0 || result.Status != "within_scope" || len(result.ChangesSinceBegin) != 0 || len(result.OutOfScopeChanges) != 0 {
			t.Fatalf("実名不変なのに差分が出ました: code=%d result=%+v", code, result)
		}
	})
}

func TestWindowsParentDirectoryAndTrackedCaseOnlyRenameDetected(t *testing.T) {
	t.Parallel()
	t.Run("親ディレクトリの大小文字改名を検出する", func(t *testing.T) {
		dir := repo(t)
		write(t, dir, "Src/Widget.ts", "export const id = 1\n")
		beginForCheck(t, dir, "other.md")

		if err := os.Rename(filepath.Join(dir, "Src"), filepath.Join(dir, "src")); err != nil {
			t.Fatal(err)
		}
		result, code := Check(dir, "")
		if code != 1 || result.Status != "out_of_scope" || len(result.ChangesSinceBegin) != 2 || len(result.OutOfScopeChanges) != 2 {
			t.Fatalf("親ディレクトリの大小文字改名を検出できません: code=%d result=%+v", code, result)
		}
		if result.ChangesSinceBegin[0].Path != "Src/Widget.ts" || result.ChangesSinceBegin[0].Kind != "deleted" ||
			result.ChangesSinceBegin[1].Path != "src/Widget.ts" || result.ChangesSinceBegin[1].Kind != "added" {
			t.Fatalf("親ディレクトリ改名の差分が不正です: %+v", result.ChangesSinceBegin)
		}
	})

	t.Run("追跡済みファイルのgit mvによる大小文字改名を作業ツリーとインデックスで検出する", func(t *testing.T) {
		dir := repo(t)
		write(t, dir, "src/Tracked.ts", "export const v = 1\n")
		testGit(t, dir, "add", "src/Tracked.ts")
		commit(t, dir)
		beginForCheck(t, dir, "other.md")

		testGit(t, dir, "mv", "src/Tracked.ts", "src/tracked.ts")
		result, code := Check(dir, "")
		if code != 1 || result.Status != "out_of_scope" || len(result.ChangesSinceBegin) != 2 || len(result.IndexChanges) != 2 || len(result.OutOfScopeChanges) != 4 {
			t.Fatalf("追跡済みの大小文字改名を検出できません: code=%d result=%+v", code, result)
		}
		if result.ChangesSinceBegin[0].Path != "src/Tracked.ts" || result.ChangesSinceBegin[0].Kind != "deleted" ||
			result.ChangesSinceBegin[1].Path != "src/tracked.ts" || result.ChangesSinceBegin[1].Kind != "added" ||
			result.IndexChanges[0].Path != "src/Tracked.ts" || result.IndexChanges[0].Kind != "deleted" ||
			result.IndexChanges[1].Path != "src/tracked.ts" || result.IndexChanges[1].Kind != "added" {
			t.Fatalf("追跡済み改名の差分が不正です: worktree=%+v index=%+v", result.ChangesSinceBegin, result.IndexChanges)
		}
	})

	t.Run("追跡済みファイルの作業ツリーのみの大小文字改名を検出する", func(t *testing.T) {
		dir := repo(t)
		write(t, dir, "src/Tracked.ts", "export const v = 1\n")
		testGit(t, dir, "add", "src/Tracked.ts")
		commit(t, dir)
		beginForCheck(t, dir, "other.md")

		if err := os.Rename(filepath.Join(dir, "src", "Tracked.ts"), filepath.Join(dir, "src", "tracked.ts")); err != nil {
			t.Fatal(err)
		}
		result, code := Check(dir, "")
		if code != 1 || result.Status != "out_of_scope" || len(result.ChangesSinceBegin) != 2 || len(result.IndexChanges) != 0 || len(result.OutOfScopeChanges) != 2 {
			t.Fatalf("作業ツリーのみの大小文字改名を検出できません: code=%d result=%+v", code, result)
		}
		if result.ChangesSinceBegin[0].Path != "src/Tracked.ts" || result.ChangesSinceBegin[0].Kind != "deleted" ||
			result.ChangesSinceBegin[1].Path != "src/tracked.ts" || result.ChangesSinceBegin[1].Kind != "added" {
			t.Fatalf("作業ツリー改名の差分が不正です: %+v", result.ChangesSinceBegin)
		}
	})
}

func TestWindowsDanglingSymlinkAndIgnoredCaseRename(t *testing.T) {
	t.Parallel()
	t.Run("リンク先が存在しないシンボリックリンクでも照合と大小文字改名検出ができる", func(t *testing.T) {
		dir := repo(t)
		missingTarget := filepath.Join(t.TempDir(), "does-not-exist.txt")
		if err := os.Symlink(missingTarget, filepath.Join(dir, "BrokenLink")); err != nil {
			t.Skipf("この環境ではリンクを作成できません: %v", err)
		}
		beginForCheck(t, dir, "other.md")

		unchanged, code := Check(dir, "")
		if code != 0 || len(unchanged.ChangesSinceBegin) != 0 {
			t.Fatalf("未変更の壊れたシンボリックリンクで差分が出ました: code=%d result=%+v", code, unchanged)
		}
		if err := os.Rename(filepath.Join(dir, "BrokenLink"), filepath.Join(dir, "brokenlink")); err != nil {
			t.Fatal(err)
		}
		renamed, code := Check(dir, "")
		if code != 1 || renamed.Status != "out_of_scope" || len(renamed.ChangesSinceBegin) != 2 {
			t.Fatalf("シンボリックリンクの大小文字改名を検出できません: code=%d result=%+v", code, renamed)
		}
		if renamed.ChangesSinceBegin[0].Path != "BrokenLink" || renamed.ChangesSinceBegin[0].Kind != "deleted" ||
			renamed.ChangesSinceBegin[1].Path != "brokenlink" || renamed.ChangesSinceBegin[1].Kind != "added" {
			t.Fatalf("シンボリックリンク改名の差分が不正です: %+v", renamed.ChangesSinceBegin)
		}
	})

	t.Run("無視対象になった記録済みファイルの大小文字改名をinclude-ignoredで検出する", func(t *testing.T) {
		dir := repo(t)
		write(t, dir, "logs/Known.log", "開始時")
		beginForCheck(t, dir, ".gitignore")
		write(t, dir, ".gitignore", "/logs/\n")
		if err := os.Rename(filepath.Join(dir, "logs", "Known.log"), filepath.Join(dir, "logs", "known.log")); err != nil {
			t.Fatal(err)
		}
		result, code := CheckWithOptions(dir, "", Options{IncludeIgnored: []string{"logs/Known.log"}})
		if code != 1 || result.Status != "out_of_scope" || !result.Coverage.Complete {
			t.Fatalf("明示照合で大小文字改名の削除を検出できません: code=%d result=%+v", code, result)
		}
		if len(result.OutOfScopeChanges) != 1 || result.OutOfScopeChanges[0].(Change).Path != "logs/Known.log" || result.OutOfScopeChanges[0].(Change).Kind != "deleted" {
			t.Fatalf("範囲外の変更が不正です: %+v", result.OutOfScopeChanges)
		}
	})
}
