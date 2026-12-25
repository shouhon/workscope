package baseline

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestListRecordsWithoutCheckingCurrentHead(t *testing.T) {
	t.Parallel()
	for _, worktree := range []bool{false, true} {
		t.Run(map[bool]string{false: "通常", true: "worktree"}[worktree], func(t *testing.T) {
			dir := repo(t)
			if worktree {
				other := filepath.Join(t.TempDir(), "追加 作業ツリー")
				testGit(t, dir, "worktree", "add", "--detach", "-q", other)
				dir = other
			}
			var want []RecordSummary
			for _, task := range []string{"", "日本語 作業A", "日本語 作業a"} {
				result, code := Begin(dir, []string{"tracked.txt", "future"}, false, task)
				if code != 0 {
					t.Fatalf("記録失敗: %d %+v", code, result)
				}
				var record Record
				if err := json.Unmarshal(taskData(t, dir, task), &record); err != nil {
					t.Fatal(err)
				}
				want = append(want, RecordSummary{Task: task, Default: task == "", BaselineID: result.BaselineID, CreatedAt: record.CreatedAt, AllowCount: 2})
			}
			write(t, dir, "tracked.txt", "HEADを変更する本文")
			testGit(t, dir, "add", "tracked.txt")
			commit(t, dir)
			protected := map[string][]byte{}
			for _, task := range []string{"", "日本語 作業A", "日本語 作業a"} {
				protected[filepath.Join(dir, stateName, RecordName(task))] = taskData(t, dir, task)
			}
			for _, name := range []string{"tracked.txt", ".git"} {
				full := filepath.Join(dir, name)
				if info, err := os.Stat(full); err == nil && info.Mode().IsRegular() {
					protected[full], err = os.ReadFile(full)
					if err != nil {
						t.Fatal(err)
					}
				}
			}
			for _, args := range [][]string{{"--git-path", "index"}, {"--git-path", "HEAD"}, {"--git-common-dir"}} {
				name, err := gitLine(dir, nil, Options{}, append([]string{"rev-parse", "--path-format=absolute"}, args...)...)
				if err != nil {
					t.Fatal(err)
				}
				if args[0] == "--git-common-dir" {
					name = filepath.Join(name, "config")
				}
				protected[name], err = os.ReadFile(name)
				if err != nil {
					t.Fatal(err)
				}
			}
			for range 2 {
				result, code := List(dir, Options{TrustRepository: dir})
				if code != 0 || result.Status != "listed" || result.Command != "list" || len(result.Issues) != 0 || !reflect.DeepEqual(result.Records, want) {
					t.Fatalf("HEAD変更後の一覧が不正: %d %+v", code, result)
				}
			}
			checked, code := Check(dir, "日本語 作業A")
			if code != 2 || checked.Status != "unknown" {
				t.Fatalf("一覧が照合を成功扱いにしました: %d %+v", code, checked)
			}
			for name, before := range protected {
				after, err := os.ReadFile(name)
				if err != nil || !bytes.Equal(before, after) {
					t.Fatalf("一覧が既存状態を変更しました: %s %v", name, err)
				}
			}
		})
	}
}

func TestListDistinguishesMissingStateFromInvalidRecords(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"missing", "empty", "broken", "version", "root", "task", "extra", "symlink"} {
		t.Run(kind, func(t *testing.T) {
			dir := repo(t)
			if kind == "missing" {
				result, code := List(dir, Options{})
				if code != 0 || result.Status != "listed" || result.Records == nil || len(result.Records) != 0 {
					t.Fatalf("未作成の保存先の一覧が不正: %d %+v", code, result)
				}
				if _, err := os.Stat(filepath.Join(dir, stateName)); !os.IsNotExist(err) {
					t.Fatal("一覧が状態保存先を作成しました")
				}
				return
			}
			if kind == "empty" {
				if err := os.Mkdir(filepath.Join(dir, stateName), 0700); err != nil {
					t.Fatal(err)
				}
			} else {
				if result, code := Begin(dir, []string{"future"}, false, ""); code != 0 {
					t.Fatalf("準備失敗: %d %+v", code, result)
				}
				record, original := readRecord(t, dir)
				switch kind {
				case "broken":
					write(t, dir, stateName+"/"+recordName, "{")
				case "version", "root", "task":
					if kind == "version" {
						record.SchemaVersion++
					} else if kind == "root" {
						record.Root = t.TempDir()
					} else {
						record.Task = "別の名前"
					}
					data, err := json.Marshal(record)
					if err != nil {
						t.Fatal(err)
					}
					write(t, dir, stateName+"/"+recordName, string(data))
				case "extra":
					write(t, dir, stateName+"/other.txt", "別用途")
				case "symlink":
					external := filepath.Join(t.TempDir(), "external.json")
					if err := os.WriteFile(external, original, 0600); err != nil {
						t.Fatal(err)
					}
					if err := os.Remove(filepath.Join(dir, stateName, recordName)); err != nil {
						t.Fatal(err)
					}
					if err := os.Symlink(external, filepath.Join(dir, stateName, recordName)); err != nil {
						t.Skipf("リンクを作成できません: %v", err)
					}
				}
			}
			result, code := List(dir, Options{})
			if code != 2 || result.Status != "unknown" || len(result.Issues) == 0 || len(result.Records) != 0 {
				t.Fatalf("不正な状態を空の正常一覧にしました: %d %+v", code, result)
			}
		})
	}
}

func TestListCurrentHeadAndLimit(t *testing.T) {
	t.Parallel()
	for _, worktree := range []bool{false, true} {
		t.Run(map[bool]string{false: "通常", true: "worktree"}[worktree], func(t *testing.T) {
			dir := repo(t)
			if worktree {
				other := filepath.Join(t.TempDir(), "追加 作業ツリー")
				testGit(t, dir, "worktree", "add", "--detach", "-q", other)
				dir = other
			}
			// 旧HEADに既定記録と名前付きタスクを作成する。
			for _, task := range []string{"", "旧タスクA"} {
				if result, code := Begin(dir, []string{"tracked.txt"}, false, task); code != 0 {
					t.Fatalf("旧HEAD記録失敗: %d %+v", code, result)
				}
				time.Sleep(5 * time.Millisecond)
			}
			// HEAD を進める。
			write(t, dir, "tracked.txt", "新HEADの本文")
			testGit(t, dir, "add", "tracked.txt")
			commit(t, dir)

			// 現在HEADに一致する記録がまだ0件のとき。
			zero, code := List(dir, Options{CurrentHeadOnly: true})
			if code != 0 || zero.Status != "listed" || len(zero.Records) != 0 || zero.TotalCount != nil || zero.HasMore != nil {
				t.Fatalf("現在HEAD一致0件が不正: %d %+v", code, zero)
			}

			// 現在HEADに複数記録を作成する（作成日時順に差をつける）。
			for _, task := range []string{"新タスクZ", "新タスクA"} {
				if result, code := Begin(dir, []string{"tracked.txt"}, false, task); code != 0 {
					t.Fatalf("現在HEAD記録失敗: %d %+v", code, result)
				}
				time.Sleep(5 * time.Millisecond)
			}

			// 既定呼び出し（オプション未指定）は全4件・タスク名昇順・TotalCount/HasMore なし。
			all, code := List(dir, Options{})
			if code != 0 || len(all.Records) != 4 || all.TotalCount != nil || all.HasMore != nil {
				t.Fatalf("既定一覧が不正: %d %+v", code, all)
			}
			if !all.Records[0].Default || all.Records[1].Task != "新タスクA" || all.Records[2].Task != "新タスクZ" || all.Records[3].Task != "旧タスクA" {
				t.Fatalf("既定一覧の並び順が不正: %+v", all.Records)
			}

			// --current-head 単独は現在HEADの2件・タスク名昇順。
			cur, code := List(dir, Options{CurrentHeadOnly: true})
			if code != 0 || len(cur.Records) != 2 || cur.TotalCount != nil || cur.HasMore != nil {
				t.Fatalf("現在HEAD絞り込みが不正: %d %+v", code, cur)
			}
			if cur.Records[0].Task != "新タスクA" || cur.Records[1].Task != "新タスクZ" {
				t.Fatalf("現在HEAD絞り込みの並び順が不正: %+v", cur.Records)
			}

			// --limit 単独は作成日時の新しい順で先頭2件（新タスクA → 新タスクZ）、TotalCount=4、HasMore=true。
			limited, code := List(dir, Options{Limit: 2})
			if code != 0 || len(limited.Records) != 2 || limited.TotalCount == nil || *limited.TotalCount != 4 || limited.HasMore == nil || !*limited.HasMore {
				t.Fatalf("件数制限が不正: %d %+v", code, limited)
			}
			if limited.Records[0].Task != "新タスクA" || limited.Records[1].Task != "新タスクZ" {
				t.Fatalf("件数制限の新しい順が不正: %+v", limited.Records)
			}

			// --limit が総件数以上なら HasMore=false。
			notMore, code := List(dir, Options{Limit: 4})
			if code != 0 || len(notMore.Records) != 4 || notMore.TotalCount == nil || *notMore.TotalCount != 4 || notMore.HasMore == nil || *notMore.HasMore {
				t.Fatalf("件数上限ちょうどが不正: %d %+v", code, notMore)
			}

			// --current-head と --limit の併用。
			both, code := List(dir, Options{CurrentHeadOnly: true, Limit: 1})
			if code != 0 || len(both.Records) != 1 || both.Records[0].Task != "新タスクA" || both.TotalCount == nil || *both.TotalCount != 2 || both.HasMore == nil || !*both.HasMore {
				t.Fatalf("併用結果が不正: %d %+v", code, both)
			}

			// 負の Limit は 64。
			neg, code := List(dir, Options{Limit: -1})
			if code != 64 || neg.Status != "invalid_arguments" {
				t.Fatalf("負の件数制限を拒否しませんでした: %d %+v", code, neg)
			}

			// 破損記録がある場合は絞り込みや件数制限で隠さず終了コード2。
			write(t, dir, stateName+"/"+recordName, "{")
			for _, opts := range []Options{{CurrentHeadOnly: true}, {Limit: 1}, {CurrentHeadOnly: true, Limit: 1}} {
				broken, code := List(dir, opts)
				if code != 2 || broken.Status != "unknown" || len(broken.Records) != 0 || len(broken.Issues) == 0 {
					t.Fatalf("破損記録を絞り込み/件数制限で隠しました (%+v): %d %+v", opts, code, broken)
				}
			}
		})
	}
}

func TestListCurrentHeadBeforeFirstCommit(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	testGit(t, dir, "init", "-q", "--initial-branch=main")
	testGit(t, dir, "config", "core.autocrlf", "false")
	write(t, dir, "new.txt", "初回前")
	if res, code := Begin(dir, []string{"new.txt"}, false, "初回前タスク"); code != 0 {
		t.Fatalf("初回コミット前の記録失敗: %d %+v", code, res)
	}
	listed, code := List(dir, Options{CurrentHeadOnly: true})
	if code != 0 || len(listed.Records) != 1 || listed.Records[0].Task != "初回前タスク" {
		t.Fatalf("初回コミット前の現在HEAD一致が不正: %d %+v", code, listed)
	}
}
