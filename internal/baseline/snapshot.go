package baseline

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"unicode/utf8"
)

type snapshot struct {
	Head       string
	Index      []IndexEntry
	Files      []Entry
	Changes    []GitChange
	Submodules []string
	Issues     []Issue
}

func (r *repository) readEntry(name string) (Entry, error) {
	entry := Entry{Path: name, Kind: "missing"}
	if err := r.safeParents(name); err != nil {
		var f *failure
		if errors.As(err, &f) && f.issue.Code == "unsafe_parent" {
			// 通常ファイルへ変わった親の配下は存在しない。リンクの親はたどらない。
			if info, statErr := r.fs.Lstat(f.issue.Path); statErr == nil && info.Mode().IsRegular() {
				return entry, nil
			}
		}
		return entry, err
	}
	before, err := r.fs.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return entry, nil
	}
	if err != nil {
		return entry, fail("unreadable_path", "対象を読み取れません。", name)
	}
	exact, err := exactRelPath(r.root, name)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return entry, fail("snapshot_changed", "読み取り中に対象が変化しました。", name)
		}
		return entry, fail("unreadable_path", "対象の実名を確認できません。", name)
	}
	if !exact {
		return entry, nil
	}
	switch {
	case before.Mode()&os.ModeSymlink != 0:
		entry.Kind = "symlink"
		entry.Target, err = r.fs.Readlink(name)
		if err != nil {
			return entry, fail("unreadable_link", "リンク先の文字列を読み取れません。", name)
		}
		if !utf8.ValidString(entry.Target) {
			return entry, fail("unsupported_encoding", "リンク先の文字列をUTF-8で記録できません。", name)
		}
		hash := sha256.Sum256([]byte(entry.Target))
		entry.SHA256 = hex.EncodeToString(hash[:])
	case before.IsDir():
		entry.Kind = "directory"
	case before.Mode().IsRegular():
		entry.Kind = "file"
		file, err := r.fs.Open(name)
		if err != nil {
			return entry, fail("unreadable_path", "ファイルを開けません。", name)
		}
		opened, statErr := file.Stat()
		if statErr != nil || !os.SameFile(before, opened) || !opened.Mode().IsRegular() {
			file.Close()
			return entry, fail("snapshot_changed", "読み取り中に対象が変化しました。", name)
		}
		hash := sha256.New()
		_, copyErr := io.Copy(hash, file)
		after, statErr := file.Stat()
		closeErr := file.Close()
		if copyErr != nil || statErr != nil || closeErr != nil {
			return entry, fail("unreadable_path", "ファイル全体を読み取れません。", name)
		}
		if before.Size() != after.Size() || before.ModTime() != after.ModTime() {
			return entry, fail("snapshot_changed", "読み取り中にファイルが変化しました。", name)
		}
		entry.SHA256 = hex.EncodeToString(hash.Sum(nil))
	default:
		return entry, fail("unsupported_kind", "通常のファイル・ディレクトリ・リンク以外は記録できません。", name)
	}
	after, err := r.fs.Lstat(name)
	if err != nil || !os.SameFile(before, after) || before.Mode() != after.Mode() || before.ModTime() != after.ModTime() {
		return entry, fail("snapshot_changed", "読み取り中に対象が変化しました。", name)
	}
	return entry, nil
}

func (r *repository) collect(previous []Entry) (snapshot, error) {
	s := snapshot{Files: []Entry{}, Changes: []GitChange{}, Submodules: []string{}, Issues: []Issue{}}
	var err error
	s.Head, err = r.head()
	if err != nil {
		return s, err
	}
	s.Index, err = r.index()
	if err != nil {
		return s, err
	}
	tracked := map[string]bool{}
	indexKeys := map[string]bool{}
	for _, entry := range s.Index {
		if r.protected(entry.Path) {
			continue
		}
		if entry.Mode == "160000" {
			if len(s.Submodules) == 0 || s.Submodules[len(s.Submodules)-1] != entry.Path {
				s.Submodules = append(s.Submodules, entry.Path)
			}
			continue
		}
		tracked[entry.Path] = true
		indexKeys[pathKey(entry.Path)] = true
	}
	for _, name := range s.Submodules {
		s.Issues = append(s.Issues, Issue{Code: "unsupported_submodule", Message: "サブモジュールは判定対象外のため、完全な記録・照合はできません。", Path: name})
	}
	inSubmodule := func(name string) bool {
		for _, module := range s.Submodules {
			if beneath(name, module) {
				return true
			}
		}
		return false
	}
	previousNames := []string{}
	for _, entry := range previous {
		if !tracked[entry.Path] && !inSubmodule(entry.Path) && r.safeParents(entry.Path) == nil {
			previousNames = append(previousNames, entry.Path)
		}
	}
	ignoredPrevious, err := r.ignored(previousNames)
	if err != nil {
		return s, err
	}
	includeIgnored := map[string]bool{}
	for _, name := range r.options.IncludeIgnored {
		includeIgnored[pathKey(name)] = true
	}
	// 無視対象の再照合は明示された記録済みパスだけに限り、配下の探索はしない。
	for _, entry := range previous {
		if ignoredPrevious[entry.Path] && !includeIgnored[pathKey(entry.Path)] {
			s.Issues = append(s.Issues, Issue{Code: "coverage_changed", Message: "開始時の対象が無視された未追跡パスへ変わったため、内容を照合しません。この対象だけを再照合する場合は、同じタスクで check --include-ignored <このファイルのルート相対パス> を指定してください。複数件は繰り返し指定でき、開始記録は更新しません。詳しくは workscope check --help を確認してください。", Path: entry.Path})
			continue
		}
		if !inSubmodule(entry.Path) {
			tracked[entry.Path] = true
		}
	}
	entries := map[string]Entry{}
	trackedNames := make([]string, 0, len(tracked))
	for name := range tracked {
		trackedNames = append(trackedNames, name)
	}
	sort.Strings(trackedNames)
	for _, name := range trackedNames {
		entry, err := r.readEntry(name)
		if err != nil {
			s.Issues = append(s.Issues, describeError(err))
			continue
		}
		entries[name] = entry
		r.progress.file(entry)
	}
	// 同じ深さのディレクトリ直下をまとめて check-ignore へ渡し、無視された配下へは進入しない。
	queue := []string{"."}
	for len(queue) > 0 {
		var candidates []string
		for _, dir := range queue {
			if err := r.safeParents(filepath.Join(dir, "_")); err != nil {
				s.Issues = append(s.Issues, describeError(err))
				continue
			}
			file, err := r.fs.Open(dir)
			if err != nil {
				s.Issues = append(s.Issues, describeError(fail("unreadable_directory", "ディレクトリを開けません。", dir)))
				continue
			}
			children, readErr := file.ReadDir(-1)
			file.Close()
			if readErr != nil {
				s.Issues = append(s.Issues, describeError(fail("unreadable_directory", "ディレクトリを読み取れません。", dir)))
				continue
			}
			sort.Slice(children, func(i, j int) bool { return children[i].Name() < children[j].Name() })
			for _, child := range children {
				name := filepath.ToSlash(filepath.Join(dir, child.Name()))
				if r.protected(name) {
					continue
				}
				if inSubmodule(name) {
					continue
				}
				info, err := r.fs.Lstat(name)
				if err != nil {
					if errors.Is(err, fs.ErrNotExist) {
						s.Issues = append(s.Issues, Issue{Code: "snapshot_changed", Message: "列挙中に対象を確認できなくなりました。", Path: name})
					} else {
						s.Issues = append(s.Issues, Issue{Code: "unreadable_path", Message: "対象を読み取れません。", Path: name})
					}
					continue
				}
				if info.IsDir() && info.Mode()&os.ModeSymlink == 0 {
					candidates = append(candidates, name+"/")
					continue
				}
				if _, exists := entries[name]; exists {
					continue
				}
				candidates = append(candidates, name)
			}
		}
		if len(candidates) == 0 {
			break
		}
		ignored, err := r.ignored(candidates)
		if err != nil {
			s.Issues = append(s.Issues, describeError(err))
			break
		}
		var nextQueue []string
		for _, name := range candidates {
			if ignored[name] {
				continue
			}
			if strings.HasSuffix(name, "/") {
				nextQueue = append(nextQueue, strings.TrimSuffix(name, "/"))
				continue
			}
			entry, err := r.readEntry(name)
			if err != nil {
				s.Issues = append(s.Issues, describeError(err))
				continue
			}
			if entry.Kind == "missing" {
				s.Issues = append(s.Issues, Issue{Code: "snapshot_changed", Message: "列挙中に対象が削除されました。", Path: name})
				continue
			}
			entries[name] = entry
			r.progress.file(entry)
			if !indexKeys[pathKey(name)] {
				s.Changes = append(s.Changes, GitChange{name, "??"})
			}
		}
		queue = nextQueue
	}
	// 未追跡ファイルは上でリンクをたどらず列挙済み。Gitには追跡済みだけを問い合わせる。
	data, err := r.git(nil, "status", "--porcelain=v1", "-z", "--untracked-files=no", "--ignore-submodules=all", "--no-renames")
	if err != nil {
		return s, failGit("status_unreadable", "Gitの変更状態を読み取れません。", err)
	}
	changes, err := parseStatus(data)
	if err != nil {
		return s, err
	}
	for _, change := range changes {
		if !r.protected(change.Path) {
			s.Changes = append(s.Changes, change)
		}
	}
	for _, entry := range entries {
		s.Files = append(s.Files, entry)
	}
	sort.Slice(s.Files, func(i, j int) bool { return s.Files[i].Path < s.Files[j].Path })
	sort.Slice(s.Changes, func(i, j int) bool { return s.Changes[i].Path < s.Changes[j].Path })
	s.Issues = sortedIssues(s.Issues)
	filtered := []IndexEntry{}
	for _, entry := range s.Index {
		if !r.protected(entry.Path) {
			filtered = append(filtered, entry)
		}
	}
	// 取得中のHEAD・インデックスの変化は、完全な再取得と合わせて検出する。
	head, err := r.head()
	if err != nil {
		return s, err
	}
	index, err := r.index()
	if err != nil {
		return s, err
	}
	if head != s.Head || !reflect.DeepEqual(index, s.Index) {
		return s, fail("snapshot_changed", "取得中にHEADまたはインデックスが変化しました。", "")
	}
	s.Index = filtered
	return s, nil
}

func (r *repository) stableSnapshot(previous []Entry) (snapshot, error) {
	r.progress.pass(1)
	first, err := r.collect(previous)
	if err != nil {
		return first, err
	}
	r.progress.pass(2)
	second, err := r.collect(previous)
	if err != nil {
		return second, err
	}
	if !reflect.DeepEqual(first, second) {
		return second, fail("snapshot_changed", "記録中に対象が変化しました。変更が止まってから再実行してください。", "")
	}
	return second, nil
}

func describeError(err error) Issue {
	var f *failure
	if errors.As(err, &f) {
		return f.issue
	}
	return Issue{Code: "record_failed", Message: fmt.Sprintf("開始記録を作成できません: %v", err)}
}
