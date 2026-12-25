package baseline

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestBeginAllowFromCopiesPathsOnlyAndBuildsFreshBaseline(t *testing.T) {
	t.Parallel()
	for _, worktree := range []bool{false, true} {
		t.Run(map[bool]string{false: "通常", true: "worktree"}[worktree], func(t *testing.T) {
			dir := repo(t)
			if worktree {
				other := filepath.Join(t.TempDir(), "追加 作業ツリー")
				testGit(t, dir, "worktree", "add", "--detach", "-q", other)
				dir = other
			}
			write(t, dir, "extra.txt", "初期本文")
			write(t, dir, "vanish.txt", "後で消す本文")
			testGit(t, dir, "add", "extra.txt", "vanish.txt")
			commit(t, dir)

			// 既定記録と名前付き記録（--extend 履歴あり）を旧HEADで作成する。
			if res, code := Begin(dir, []string{"tracked.txt"}, false, ""); code != 0 {
				t.Fatalf("既定記録失敗: %d %+v", code, res)
			}
			if res, code := Begin(dir, []string{"tracked.txt", "vanish.txt", "future-dir"}, false, "元タスク"); code != 0 {
				t.Fatalf("元タスク記録失敗: %d %+v", code, res)
			}
			if res, code := BeginWithOptions(dir, []string{"extra.txt"}, false, "元タスク", Options{Extend: true, Reason: "範囲を拡張"}); code != 0 {
				t.Fatalf("元タスク拡張失敗: %d %+v", code, res)
			}
			srcRawBefore := taskData(t, dir, "元タスク")
			var srcRecord Record
			if err := json.Unmarshal(srcRawBefore, &srcRecord); err != nil {
				t.Fatal(err)
			}

			// HEAD・ファイル状態・種別を変化させる（vanish.txt を削除、future-dir をディレクトリ化）。
			if err := os.Remove(filepath.Join(dir, "vanish.txt")); err != nil {
				t.Fatal(err)
			}
			write(t, dir, "future-dir/item.txt", "新規ディレクトリ配下")
			write(t, dir, "tracked.txt", "新HEADで更新")
			write(t, dir, "added.txt", "追加許容用")
			testGit(t, dir, "add", "-A")
			commit(t, dir)

			// --allow-from と追加 --allow を併用して新規タスクを作成する。
			res, code := BeginWithOptions(dir, []string{"added.txt", "tracked.txt"}, false, "後続タスク", Options{AllowFrom: "元タスク"})
			if code != 0 || res.Status != "recorded" || res.BaselineID == srcRecord.ID || len(res.ScopeExtensions) != 0 || len(res.InitialAllow) != 0 {
				t.Fatalf("--allow-from での記録作成に失敗: %d %+v", code, res)
			}
			// 参照元記録が1バイトも変更されていないこと。
			if !bytes.Equal(srcRawBefore, taskData(t, dir, "元タスク")) {
				t.Fatal("参照元の開始記録が変更されました")
			}

			var dstRecord Record
			if err := json.Unmarshal(taskData(t, dir, "後続タスク"), &dstRecord); err != nil {
				t.Fatal(err)
			}
			if dstRecord.Head == srcRecord.Head || dstRecord.ID == srcRecord.ID || dstRecord.InitialAllow != nil || dstRecord.ScopeExtensions != nil {
				t.Fatalf("参照元のHEAD・ID・拡張履歴を流用しました: src=%+v dst=%+v", srcRecord.Head, dstRecord)
			}
			wantAllow := []Allowed{
				{Path: "added.txt", Kind: "file"},
				{Path: "extra.txt", Kind: "file"},
				{Path: "future-dir", Kind: "directory"},
				{Path: "tracked.txt", Kind: "file"},
				{Path: "vanish.txt", Kind: "future"},
			}
			if !reflect.DeepEqual(dstRecord.Allow, wantAllow) {
				t.Fatalf("引き継いだ許容パスまたは再判定種別が不正: got=%+v want=%+v", dstRecord.Allow, wantAllow)
			}

			// 引き継いだ範囲内の編集は within_scope、範囲外は out_of_scope になる。
			write(t, dir, "extra.txt", "引き継ぎ範囲内の編集")
			if chk, code := Check(dir, "後続タスク"); code != 0 || chk.Status != "within_scope" {
				t.Fatalf("引き継ぎ範囲内の照合失敗: %d %+v", code, chk)
			}
			write(t, dir, "outside.txt", "範囲外")
			if chk, code := Check(dir, "後続タスク"); code != 1 || chk.Status != "out_of_scope" {
				t.Fatalf("範囲外変更を検出できません: %d %+v", code, chk)
			}
			if err := os.Remove(filepath.Join(dir, "outside.txt")); err != nil {
				t.Fatal(err)
			}

			// --allow-from-default で既定記録から引き継げること。
			fromDef, code := BeginWithOptions(dir, nil, false, "既定から引き継ぎ", Options{AllowFromDefault: true})
			if code != 0 || fromDef.Status != "recorded" {
				t.Fatalf("--allow-from-default 失敗: %d %+v", code, fromDef)
			}
			var defDst Record
			if err := json.Unmarshal(taskData(t, dir, "既定から引き継ぎ"), &defDst); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(defDst.Allow, []Allowed{{Path: "tracked.txt", Kind: "file"}}) {
				t.Fatalf("既定記録からの引き継ぎ範囲が不正: %+v", defDst.Allow)
			}

			// 同名タスクへの --replace なしは baseline_exists (2) で既存記録を保持する。
			beforeDst := taskData(t, dir, "後続タスク")
			collision, code := BeginWithOptions(dir, nil, false, "後続タスク", Options{AllowFrom: "元タスク"})
			if code != 2 || collision.Issues[0].Code != "baseline_exists" || !bytes.Equal(beforeDst, taskData(t, dir, "後続タスク")) {
				t.Fatalf("既存タスクの上書き保護が不正: %d %+v", code, collision)
			}

			// --replace と --allow-from の併用で同じタスクを取り直せること。
			replaced, code := BeginWithOptions(dir, nil, true, "後続タスク", Options{AllowFrom: "後続タスク"})
			if code != 0 || replaced.Status != "recorded" || replaced.BaselineID == dstRecord.ID {
				t.Fatalf("--replace --allow-from に失敗: %d %+v", code, replaced)
			}
		})
	}
}

func TestBeginAllowFromRejectsInvalidAndMissingSources(t *testing.T) {
	t.Parallel()
	dir := repo(t)

	// 保存先未作成で参照元指定 -> baseline_missing (2)、.workscope を作らない。
	res, code := BeginWithOptions(dir, nil, false, "新規", Options{AllowFrom: "不在"})
	if code != 2 || res.Issues[0].Code != "baseline_missing" {
		t.Fatalf("未作成保存先での参照元不在が不正: %d %+v", code, res)
	}
	if _, err := os.Stat(filepath.Join(dir, stateName)); !os.IsNotExist(err) {
		t.Fatal("参照元不在で状態保存先を作成しました")
	}

	// 既定記録不在で --allow-from-default -> baseline_missing (2)。
	res, code = BeginWithOptions(dir, nil, false, "新規", Options{AllowFromDefault: true})
	if code != 2 || res.Issues[0].Code != "baseline_missing" {
		t.Fatalf("既定記録不在が不正: %d %+v", code, res)
	}

	// 空の .workscope がある状態での --allow-from -> foreign_state (2)。
	if err := os.Mkdir(filepath.Join(dir, stateName), 0700); err != nil {
		t.Fatal(err)
	}
	res, code = BeginWithOptions(dir, nil, false, "新規", Options{AllowFrom: "不在"})
	if code != 2 || res.Issues[0].Code != "foreign_state" {
		t.Fatalf("空の保存先での参照元指定が不正: %d %+v", code, res)
	}

	// 正常な記録を1つ作る。
	if res, code := Begin(dir, []string{"tracked.txt"}, false, "既存A"); code != 0 {
		t.Fatalf("準備失敗: %d %+v", code, res)
	}
	// 別名タスクが存在しても、指定参照元が無ければ黙ってフォールバックせず baseline_missing (2)。
	res, code = BeginWithOptions(dir, nil, false, "新規", Options{AllowFrom: "不在"})
	if code != 2 || res.Issues[0].Code != "baseline_missing" {
		t.Fatalf("存在しない参照元でフォールバックしました: %d %+v", code, res)
	}

	// 引数誤り（併用禁止・不正タスク名・無効な追加 --allow）はすべて 64。
	badCases := []struct {
		name  string
		allow []string
		opts  Options
	}{
		{"allow-from と allow-from-default の併用", nil, Options{AllowFrom: "既存A", AllowFromDefault: true}},
		{"extend と allow-from の併用", []string{"tracked.txt"}, Options{Extend: true, Reason: "理由", AllowFrom: "既存A"}},
		{"extend と allow-from-default の併用", []string{"tracked.txt"}, Options{Extend: true, Reason: "理由", AllowFromDefault: true}},
		{"allow-from に前後空白", nil, Options{AllowFrom: " 既存A"}},
		{"allow-from にパス区切り", nil, Options{AllowFrom: "a/b"}},
		{"追加 allow がルート外", []string{"../outside"}, Options{AllowFrom: "既存A"}},
	}
	for _, tc := range badCases {
		res, code := BeginWithOptions(dir, tc.allow, false, "新規", tc.opts)
		if code != 64 || res.Status != "invalid_arguments" {
			t.Fatalf("%s が 64 になりません: %d %+v", tc.name, code, res)
		}
	}

	// 破損した記録がある場合は 2。
	write(t, dir, stateName+"/"+RecordName("既存A"), "{")
	res, code = BeginWithOptions(dir, nil, false, "新規", Options{AllowFrom: "既存A"})
	if code != 2 || res.Issues[0].Code != "foreign_state" {
		t.Fatalf("破損した参照元を拒否しませんでした: %d %+v", code, res)
	}
}
