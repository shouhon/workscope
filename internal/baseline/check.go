package baseline

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"sync"
)

// Check は開始記録と現在の状態を照合する。対象と開始記録には書き込まない。
func Check(dir, task string, observers ...Observer) (Result, int) {
	return CheckWithOptions(dir, task, Options{}, observers...)
}

// CheckWithOptions は今回だけの指定で照合し、開始記録や設定には書き込まない。
func CheckWithOptions(dir, task string, options Options, observers ...Observer) (Result, int) {
	result := NewResult()
	result.Command = "check"
	result.Task = task
	if !validTask(task) {
		result.Status = "invalid_arguments"
		result.Coverage.Complete = false
		result.Issues = append(result.Issues, Issue{Code: "invalid_task", Message: invalidTaskMessage})
		return result, 64
	}
	progress := newProgress(observers)
	err := func() error {
		progress.stage("Git作業場所の確認")
		r, err := openRepositoryWithOptions(dir, options, progress)
		if err != nil {
			return err
		}
		defer r.fs.Close()
		result.Root = r.root
		progress.stage("開始記録の確認")
		var (
			data           []byte
			selectedRecord *Record
			verifiedState  map[string]verifiedRecord
			stateErr       error
			prefetchHead   string
			prefetchIndex  []IndexEntry
			prefetchErr    error
			firstChecker   *ignoreChecker
			prefetchWG     sync.WaitGroup
			prefetched     bool
		)
		// 状態保存先が存在する場合のみ、開始記録の検証と Pass 1 開始の Git 取得・check-ignore 起動を並行する。
		// 記録のエラーは必ず優先し、異常時は先行取得結果を破棄して回収する。
		if info, statErr := r.fs.Lstat(stateName); statErr == nil && info.IsDir() {
			prefetched = true
			firstChecker = r.newIgnoreChecker()
			firstChecker.prestart()
			prefetchWG.Add(1)
			go func() {
				defer prefetchWG.Done()
				prefetchHead, prefetchIndex, prefetchErr = r.headAndIndex()
			}()
		}
		data, selectedRecord, verifiedState, stateErr = r.existingWithCacheRecord(task, nil)
		cleanupPrefetch := func() {
			if prefetched {
				prefetchWG.Wait()
				if firstChecker != nil {
					_ = firstChecker.close()
					firstChecker = nil
				}
			}
		}
		if stateErr != nil {
			cleanupPrefetch()
			return stateErr
		}
		if data == nil {
			cleanupPrefetch()
			return fail("baseline_missing", "指定した開始記録がありません。同じタスク名を指定して begin --allow <対象> を実行してください。", stateName+"/"+RecordName(task))
		}
		var record Record
		if selectedRecord != nil {
			record = *selectedRecord
		} else if err := json.Unmarshal(data, &record); err != nil {
			cleanupPrefetch()
			return fail("baseline_unreadable", "開始記録を解析できません。", stateName+"/"+RecordName(task))
		}
		result.BaselineID = record.ID
		result.PreexistingChanges = record.PreexistingChanges
		result.InitialAllow = record.InitialAllow
		result.ScopeExtensions = record.ScopeExtensions
		included, err := r.includeIgnoredPaths(options.IncludeIgnored, record.Files)
		if err != nil {
			cleanupPrefetch()
			return err
		}
		if len(included) != 0 {
			result.Coverage.IgnoredBaselinePaths = included
			result.Coverage.Included = append(result.Coverage.Included, "explicit_ignored_baseline_paths")
			result.Coverage.Excluded[0] = "other_ignored_untracked_files"
		}
		var current snapshot
		if prefetched {
			prefetchWG.Wait()
			if prefetchErr != nil {
				if firstChecker != nil {
					_ = firstChecker.close()
				}
				return prefetchErr
			}
			r.options.IncludeIgnored = included
			current, err = r.stableSnapshotFrom(record.Files, false, prefetchHead, prefetchIndex, firstChecker)
		} else {
			r.options.IncludeIgnored = included
			current, err = r.stableSnapshot(record.Files, false)
		}
		if current.Submodules != nil {
			result.Coverage.Submodules = current.Submodules
		}
		if err != nil {
			return err
		}
		result.Issues = append(result.Issues, current.Issues...)
		if current.Head != record.Head {
			result.Issues = append(result.Issues, Issue{
				Code:    "head_changed",
				Message: "開始時からHEADが変わったため、完全な照合はできません。完全な照合には開始時と同じHEADが必要です。通常はコミット前に最終の check を行ってください。開始記録を保持し、以前の照合結果を現在の状態の成功結果として扱わず、変更後のコミットと対象差分を別途確認してください。この実行では完全照合できていないことを残してください。編集後の begin --replace で、今回の変更を検証済みにしないでください。開始時と照合時のHEADは --verbose で確認できます。詳しくは workscope check --help を確認してください。",
				Details: headChangedDetails(record.Head, current.Head),
			})
		}
		progress.stage("開始後の変更の照合")
		result.compare(record, current)
		progress.stage("開始記録の再確認")
		confirmed, _, err := r.existingWithCache(task, verifiedState)
		if err != nil || !bytes.Equal(data, confirmed) {
			return fail("baseline_changed", "照合中に開始記録が変化したか、読み取れなくなりました。再実行してください。", stateName+"/"+RecordName(task))
		}
		return nil
	}()
	if err != nil {
		result.Issues = append(result.Issues, describeError(err))
	}
	result.Issues = sortedIssues(result.Issues)
	if len(result.Issues) != 0 {
		result.Coverage.Complete = false
		var f *failure
		if errors.As(err, &f) && f.invalid {
			result.Status = "invalid_arguments"
			return result, 64
		}
		return result, 2
	}
	if len(result.OutOfScopeChanges) != 0 {
		result.Status = "out_of_scope"
		return result, 1
	}
	result.Status = "within_scope"
	return result, 0
}

func formatDiagnosticHead(head string) string {
	if head == "" {
		return "初回コミット前（HEAD未作成）"
	}
	if hexValue(head, 40, 64) {
		return head
	}
	return "未取得"
}

func headChangedDetails(recorded, current string) string {
	return fmt.Sprintf("開始時のHEAD: %s\n  照合時のHEAD: %s", formatDiagnosticHead(recorded), formatDiagnosticHead(current))
}

func sortedIssues(issues []Issue) []Issue {
	sort.Slice(issues, func(i, j int) bool {
		if issues[i].Path != issues[j].Path {
			return issues[i].Path < issues[j].Path
		}
		if issues[i].Code != issues[j].Code {
			return issues[i].Code < issues[j].Code
		}
		return issues[i].Message < issues[j].Message
	})
	unique := []Issue{}
	for _, issue := range issues {
		if len(unique) == 0 || unique[len(unique)-1] != issue {
			unique = append(unique, issue)
		}
	}
	return unique
}

func withinScope(name string, allowed []Allowed) bool {
	for _, allow := range allowed {
		if samePath(name, allow.Path) || (allow.Kind != "file" && beneath(name, allow.Path)) {
			return true
		}
	}
	return false
}

func (result *Result) compare(record Record, current snapshot) {
	before := map[string]Entry{}
	after := map[string]Entry{}
	names := map[string]bool{}
	for _, entry := range record.Files {
		before[entry.Path], names[entry.Path] = entry, true
	}
	for _, entry := range current.Files {
		after[entry.Path], names[entry.Path] = entry, true
	}
	for name := range names {
		unknown := false
		for _, issue := range current.Issues {
			// 親リンクの配下を読めなくても、安全に取得したリンク自体は比較できる。
			if issue.Code == "unsafe_parent" && samePath(name, issue.Path) && after[name].Kind != "" {
				continue
			}
			if issue.Path == "" || beneath(name, issue.Path) {
				unknown = true
				break
			}
		}
		if unknown {
			continue
		}
		old, now := before[name], after[name]
		if old.Kind == "" {
			old.Kind = "missing"
		}
		if now.Kind == "" {
			now.Kind = "missing"
		}
		if old.Kind == now.Kind && old.SHA256 == now.SHA256 {
			continue
		}
		kind := "modified"
		switch {
		case old.Kind == "missing":
			kind = "added"
		case now.Kind == "missing":
			kind = "deleted"
		case old.Kind != now.Kind:
			kind = "type_changed"
		}
		change := Change{name, "worktree", kind, old.Kind, now.Kind, old.SHA256, now.SHA256, withinScope(name, record.Allow)}
		result.ChangesSinceBegin = append(result.ChangesSinceBegin, change)
	}
	sort.Slice(result.ChangesSinceBegin, func(i, j int) bool { return result.ChangesSinceBegin[i].Path < result.ChangesSinceBegin[j].Path })
	for _, change := range result.ChangesSinceBegin {
		if !change.WithinScope {
			result.OutOfScopeChanges = append(result.OutOfScopeChanges, change)
		}
	}
	oldIndex, newIndex := groupIndex(record.Index), groupIndex(current.Index)
	indexNames := map[string]bool{}
	for name := range oldIndex {
		indexNames[name] = true
	}
	for name := range newIndex {
		indexNames[name] = true
	}
	for name := range indexNames {
		old, now := oldIndex[name], newIndex[name]
		if reflect.DeepEqual(old, now) {
			continue
		}
		kind := "modified"
		if old == nil {
			old, kind = []IndexEntry{}, "added"
		}
		if now == nil {
			now, kind = []IndexEntry{}, "deleted"
		}
		result.IndexChanges = append(result.IndexChanges, IndexChange{name, "index", kind, old, now, withinScope(name, record.Allow)})
	}
	sort.Slice(result.IndexChanges, func(i, j int) bool { return result.IndexChanges[i].Path < result.IndexChanges[j].Path })
	for _, change := range result.IndexChanges {
		if !change.WithinScope {
			result.OutOfScopeChanges = append(result.OutOfScopeChanges, change)
		}
	}
	// 範囲外はパス順、同じパスでは作業ファイル、インデックスの順にそろえる。
	sort.SliceStable(result.OutOfScopeChanges, func(i, j int) bool {
		path := func(change any) string {
			if value, ok := change.(Change); ok {
				return value.Path
			}
			return change.(IndexChange).Path
		}
		return path(result.OutOfScopeChanges[i]) < path(result.OutOfScopeChanges[j])
	})
}

func groupIndex(entries []IndexEntry) map[string][]IndexEntry {
	groups := map[string][]IndexEntry{}
	for _, entry := range entries {
		groups[entry.Path] = append(groups[entry.Path], entry)
	}
	return groups
}
