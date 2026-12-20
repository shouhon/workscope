package baseline

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"reflect"
	"sort"
	"sync"
	"sync/atomic"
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

// dirHandle は走査中に開いた親ディレクトリの *os.Root とディレクトリハンドルを参照カウントで管理する。
// 配下の読み取りが単一成分のアクセスになり、親リンクへの差し替えも防げる。
type dirHandle struct {
	root    *os.Root
	dirFile *os.File
	ownRoot bool
	refs    atomic.Int32
}

func newDirHandle(root *os.Root, dirFile *os.File, ownRoot bool) *dirHandle {
	h := &dirHandle{root: root, dirFile: dirFile, ownRoot: ownRoot}
	h.refs.Store(1)
	return h
}

func (h *dirHandle) acquire() {
	if h != nil {
		h.refs.Add(1)
	}
}

func (h *dirHandle) release() {
	if h != nil && h.refs.Add(-1) == 0 {
		if h.dirFile != nil {
			h.dirFile.Close()
		}
		if h.ownRoot && h.root != nil {
			h.root.Close()
		}
	}
}

func (r *repository) readEntry(name string) (Entry, error) {
	return r.readEntryAt(r.fs, name, name, false, sha256.New(), make([]byte, 32*1024))
}

func (r *repository) readEntryAt(fsRoot *os.Root, target, name string, verifiedByWalk bool, hasher hash.Hash, buf []byte) (Entry, error) {
	entry := Entry{Path: name, Kind: "missing"}
	if !verifiedByWalk {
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
	}
	before, err := fsRoot.Lstat(target)
	if errors.Is(err, fs.ErrNotExist) {
		return entry, nil
	}
	if err != nil {
		return entry, fail("unreadable_path", "対象を読み取れません。", name)
	}
	if !verifiedByWalk {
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
	}
	switch {
	case before.Mode()&os.ModeSymlink != 0:
		entry.Kind = "symlink"
		entry.Target, err = fsRoot.Readlink(target)
		if err != nil {
			return entry, fail("unreadable_link", "リンク先の文字列を読み取れません。", name)
		}
		if !utf8.ValidString(entry.Target) {
			return entry, fail("unsupported_encoding", "リンク先の文字列をUTF-8で記録できません。", name)
		}
		sum := sha256.Sum256([]byte(entry.Target))
		entry.SHA256 = hex.EncodeToString(sum[:])
	case before.IsDir():
		entry.Kind = "directory"
	case before.Mode().IsRegular():
		entry.Kind = "file"
		file, err := fsRoot.Open(target)
		if err != nil {
			return entry, fail("unreadable_path", "ファイルを開けません。", name)
		}
		opened, statErr := file.Stat()
		if statErr != nil || !os.SameFile(before, opened) || !opened.Mode().IsRegular() {
			file.Close()
			return entry, fail("snapshot_changed", "読み取り中に対象が変化しました。", name)
		}
		hasher.Reset()
		_, copyErr := io.CopyBuffer(hasher, file, buf)
		after, statErr := file.Stat()
		closeErr := file.Close()
		if copyErr != nil || statErr != nil || closeErr != nil {
			return entry, fail("unreadable_path", "ファイル全体を読み取れません。", name)
		}
		if before.Size() != after.Size() || before.ModTime() != after.ModTime() {
			return entry, fail("snapshot_changed", "読み取り中にファイルが変化しました。", name)
		}
		var sum [32]byte
		hasher.Sum(sum[:0])
		entry.SHA256 = hex.EncodeToString(sum[:])
	default:
		return entry, fail("unsupported_kind", "通常のファイル・ディレクトリ・リンク以外は記録できません。", name)
	}
	after, err := fsRoot.Lstat(target)
	if err != nil || !os.SameFile(before, after) || before.Mode() != after.Mode() || before.ModTime() != after.ModTime() {
		return entry, fail("snapshot_changed", "読み取り中に対象が変化しました。", name)
	}
	return entry, nil
}

type readJob struct {
	name              string
	target            string
	dir               *dirHandle
	verifiedByWalk    bool
	fromWalkUntracked bool
}

type dirQueueItem struct {
	path   string
	base   string
	parent *dirHandle
}

type walkCandidate struct {
	query string
	name  string
	base  string
	isDir bool
	dir   *dirHandle
}

type trackedHit struct {
	name string
	base string
	dir  *dirHandle
}

type dirScanResult struct {
	handle       *dirHandle
	hasGitignore bool
	candidates   []walkCandidate
	trackedHits  []trackedHit
	issues       []Issue
}

func (r *repository) scanDir(item dirQueueItem, tracked map[string]bool, inSubmodule func(string) bool) dirScanResult {
	var res dirScanResult
	var handle *dirHandle
	if item.path == "." {
		handle = item.parent
	} else {
		info, err := item.parent.root.Lstat(item.base)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				res.issues = append(res.issues, Issue{Code: "unreadable_directory", Message: "ディレクトリを開けません。", Path: item.path})
			} else {
				res.issues = append(res.issues, Issue{Code: "unreadable_path", Message: "親ディレクトリを確認できません。", Path: item.path})
			}
			return res
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() || info.Mode()&os.ModeIrregular != 0 {
			res.issues = append(res.issues, Issue{Code: "unsafe_parent", Message: "親がリンクまたは通常のディレクトリ以外のため、配下を読み取りません。", Path: item.path})
			return res
		}
		subRoot, err := item.parent.root.OpenRoot(item.base)
		if err != nil {
			res.issues = append(res.issues, Issue{Code: "unreadable_directory", Message: "ディレクトリを開けません。", Path: item.path})
			return res
		}
		file, err := subRoot.Open(".")
		if err != nil {
			subRoot.Close()
			res.issues = append(res.issues, Issue{Code: "unreadable_directory", Message: "ディレクトリを開けません。", Path: item.path})
			return res
		}
		opened, statErr := file.Stat()
		if statErr != nil || !os.SameFile(info, opened) || !opened.IsDir() {
			file.Close()
			subRoot.Close()
			res.issues = append(res.issues, Issue{Code: "unsafe_parent", Message: "親がリンクまたは通常のディレクトリ以外のため、配下を読み取りません。", Path: item.path})
			return res
		}
		children, readErr := file.ReadDir(-1)
		if readErr != nil {
			file.Close()
			subRoot.Close()
			res.issues = append(res.issues, Issue{Code: "unreadable_directory", Message: "ディレクトリを読み取れません。", Path: item.path})
			return res
		}
		handle = newDirHandle(subRoot, file, true)
		res.handle = handle
		res.hasGitignore = hasGitignoreChild(children)
		r.collectDirChildren(item.path, handle, children, tracked, inSubmodule, &res)
		return res
	}
	file, err := handle.root.Open(".")
	if err != nil {
		res.issues = append(res.issues, Issue{Code: "unreadable_directory", Message: "ディレクトリを開けません。", Path: item.path})
		return res
	}
	children, readErr := file.ReadDir(-1)
	if readErr != nil {
		file.Close()
		res.issues = append(res.issues, Issue{Code: "unreadable_directory", Message: "ディレクトリを読み取れません。", Path: item.path})
		return res
	}
	handle.dirFile = file
	handle.acquire()
	res.handle = handle
	res.hasGitignore = hasGitignoreChild(children)
	r.collectDirChildren(item.path, handle, children, tracked, inSubmodule, &res)
	return res
}

func (r *repository) collectDirChildren(dir string, handle *dirHandle, children []fs.DirEntry, tracked map[string]bool, inSubmodule func(string) bool, res *dirScanResult) {
	sort.Slice(children, func(i, j int) bool { return children[i].Name() < children[j].Name() })
	prefix := ""
	if dir != "." {
		prefix = dir + "/"
	}
	for _, child := range children {
		base := child.Name()
		name := prefix + base
		if r.protected(name) || inSubmodule(name) {
			continue
		}
		// ReadDir が返す型情報で通常のファイル・ディレクトリを判別し、不要な Lstat を省く。
		// リンクやジャンクション等の特殊種別は Lstat で厳密確認する。
		childType := child.Type()
		switch childType {
		case fs.ModeDir:
			res.candidates = append(res.candidates, walkCandidate{query: name + "/", name: name, base: base, isDir: true, dir: handle})
		case 0:
			if tracked[name] {
				res.trackedHits = append(res.trackedHits, trackedHit{name: name, base: base, dir: handle})
			} else {
				res.candidates = append(res.candidates, walkCandidate{query: name, name: name, base: base, dir: handle})
			}
		default:
			info, err := handle.root.Lstat(base)
			if err != nil {
				if errors.Is(err, fs.ErrNotExist) {
					res.issues = append(res.issues, Issue{Code: "snapshot_changed", Message: "列挙中に対象を確認できなくなりました。", Path: name})
				} else {
					res.issues = append(res.issues, Issue{Code: "unreadable_path", Message: "対象を読み取れません。", Path: name})
				}
				continue
			}
			if info.IsDir() && info.Mode()&os.ModeSymlink == 0 && info.Mode()&os.ModeIrregular == 0 {
				res.candidates = append(res.candidates, walkCandidate{query: name + "/", name: name, base: base, isDir: true, dir: handle})
				continue
			}
			if tracked[name] {
				res.trackedHits = append(res.trackedHits, trackedHit{name: name, base: base, dir: handle})
				continue
			}
			res.candidates = append(res.candidates, walkCandidate{query: name, name: name, base: base, dir: handle})
		}
	}
}

func (r *repository) collectPass(previous []Entry, needChanges bool, startHead string, startIndex []IndexEntry, checker *ignoreChecker, prestartNext bool) (snapshot, string, []IndexEntry, *ignoreChecker, error) {
	s := snapshot{
		Head:       startHead,
		Index:      startIndex,
		Files:      []Entry{},
		Changes:    []GitChange{},
		Submodules: []string{},
		Issues:     []Issue{},
	}
	tracked := make(map[string]bool, len(s.Index)+len(previous))
	indexKeys := make(map[string]bool, len(s.Index))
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
	if checker == nil {
		checker = r.newIgnoreChecker()
	}
	defer checker.close()

	previousNames := []string{}
	for _, entry := range previous {
		if !tracked[entry.Path] && !inSubmodule(entry.Path) && r.safeParents(entry.Path) == nil {
			previousNames = append(previousNames, entry.Path)
		}
	}
	ignoredPrevious, err := checker.check(previousNames)
	if err != nil {
		return s, "", nil, nil, err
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

	// begin / begin --extend で必要な追跡済み変更状態は、ファイル走査と並行して取得する。
	var (
		statusChanges []GitChange
		statusErr     error
		statusWG      sync.WaitGroup
	)
	if needChanges {
		statusWG.Add(1)
		go func() {
			defer statusWG.Done()
			data, err := r.git(nil, "status", "--porcelain=v1", "-z", "--untracked-files=no", "--ignore-submodules=all", "--no-renames")
			if err != nil {
				statusErr = failGit("status_unreadable", "Gitの変更状態を読み取れません。", err)
				return
			}
			statusChanges, statusErr = parseStatus(data)
		}()
	}

	// BFS 走査で見つかったファイルを即座に並列読み取り・ハッシュ計算へ流す。
	entries := make(map[string]Entry, len(tracked))
	var (
		resMu         sync.Mutex
		workerIssues  []Issue
		workerChanges []GitChange
	)
	workers := workerLimit(max(len(tracked), 16))
	jobs := make(chan readJob, max(workers*4, 64))
	var readWG sync.WaitGroup
	readWG.Add(workers)
	for w := 0; w < workers; w++ {
		go func() {
			defer readWG.Done()
			hasher := sha256.New()
			buf := make([]byte, 32*1024)
			nameBuf := make([]byte, 1024)
			localEntries := make([]Entry, 0, 64)
			var localIssues []Issue
			var localChanges []GitChange
			for job := range jobs {
				var (
					entry   Entry
					err     error
					handled bool
				)
				if job.verifiedByWalk && job.dir != nil {
					entry, handled, err = r.readEntryFast(job.dir, job.target, job.name, hasher, buf, nameBuf)
				}
				if !handled {
					fsRoot := r.fs
					if job.dir != nil {
						fsRoot = job.dir.root
					}
					entry, err = r.readEntryAt(fsRoot, job.target, job.name, job.verifiedByWalk, hasher, buf)
				}
				if job.dir != nil {
					job.dir.release()
				}
				if err != nil {
					localIssues = append(localIssues, describeError(err))
					continue
				}
				if job.fromWalkUntracked && entry.Kind == "missing" {
					localIssues = append(localIssues, Issue{Code: "snapshot_changed", Message: "列挙中に対象が削除されました。", Path: job.name})
					continue
				}
				localEntries = append(localEntries, entry)
				if job.fromWalkUntracked && !indexKeys[pathKey(job.name)] {
					localChanges = append(localChanges, GitChange{job.name, "??"})
				}
				r.progress.file(entry)
			}
			resMu.Lock()
			for _, entry := range localEntries {
				entries[entry.Path] = entry
			}
			workerIssues = append(workerIssues, localIssues...)
			workerChanges = append(workerChanges, localChanges...)
			resMu.Unlock()
		}()
	}

	// 同じ深さのディレクトリ直下を並列に列挙し、常駐 check-ignore で無視された配下への進入を避ける。
	seenByWalk := make(map[string]bool, len(tracked))
	rootHandle := newDirHandle(r.fs, nil, false)
	queue := []dirQueueItem{{path: ".", parent: rootHandle}}
	ignoreFailed := false
	for len(queue) > 0 {
		scanResults := make([]dirScanResult, len(queue))
		if len(queue) <= 2 {
			for i, item := range queue {
				scanResults[i] = r.scanDir(item, tracked, inSubmodule)
				item.parent.release()
			}
		} else {
			dirWorkers := workerLimit(len(queue))
			dirJobs := make(chan int, len(queue))
			for i := range queue {
				dirJobs <- i
			}
			close(dirJobs)
			var dirWG sync.WaitGroup
			dirWG.Add(dirWorkers)
			for w := 0; w < dirWorkers; w++ {
				go func() {
					defer dirWG.Done()
					for idx := range dirJobs {
						scanResults[idx] = r.scanDir(queue[idx], tracked, inSubmodule)
						queue[idx].parent.release()
					}
				}()
			}
			dirWG.Wait()
		}

		var candidates []walkCandidate
		var queries []string
		for i, res := range scanResults {
			if res.handle != nil {
				checker.registerDir(queue[i].path, res.handle.root, res.hasGitignore)
			}
			if len(res.issues) != 0 {
				s.Issues = append(s.Issues, res.issues...)
			}
			for _, hit := range res.trackedHits {
				if !seenByWalk[hit.name] {
					seenByWalk[hit.name] = true
					hit.dir.acquire()
					jobs <- readJob{name: hit.name, target: hit.base, dir: hit.dir, verifiedByWalk: true}
				}
			}
			for _, cand := range res.candidates {
				candidates = append(candidates, cand)
				queries = append(queries, cand.query)
			}
		}
		releaseHandles := func() {
			for _, res := range scanResults {
				res.handle.release()
			}
		}
		if len(candidates) == 0 {
			releaseHandles()
			break
		}
		ignored, err := checker.checkBFS(queries)
		if err != nil {
			s.Issues = append(s.Issues, describeError(err))
			ignoreFailed = true
			releaseHandles()
			break
		}
		var nextQueue []dirQueueItem
		for _, cand := range candidates {
			if ignored[cand.query] {
				continue
			}
			if cand.isDir {
				cand.dir.acquire()
				nextQueue = append(nextQueue, dirQueueItem{path: cand.name, base: cand.base, parent: cand.dir})
				continue
			}
			if !seenByWalk[cand.name] {
				seenByWalk[cand.name] = true
				cand.dir.acquire()
				jobs <- readJob{name: cand.name, target: cand.base, dir: cand.dir, verifiedByWalk: true, fromWalkUntracked: true}
			}
		}
		releaseHandles()
		queue = nextQueue
	}

	// BFS で到達しなかった追跡対象・開始時対象（削除済み、大小文字改名の旧名、無視ディレクトリ配下、親リンク配下など）は
	// 従来どおり安全確認と実名照合付きで読み取る。
	remaining := make([]string, 0)
	for name := range tracked {
		if !seenByWalk[name] {
			remaining = append(remaining, name)
		}
	}
	sort.Strings(remaining)
	for _, name := range remaining {
		jobs <- readJob{name: name, target: name, verifiedByWalk: false}
	}
	close(jobs)
	readWG.Wait()

	if err := checker.close(); err != nil && !ignoreFailed {
		s.Issues = append(s.Issues, describeError(err))
	}

	s.Issues = append(s.Issues, workerIssues...)
	s.Changes = append(s.Changes, workerChanges...)

	if needChanges {
		statusWG.Wait()
		if statusErr != nil {
			return s, "", nil, nil, statusErr
		}
		for _, change := range statusChanges {
			if !r.protected(change.Path) {
				s.Changes = append(s.Changes, change)
			}
		}
	}

	s.Files = make([]Entry, 0, len(entries))
	for _, entry := range entries {
		s.Files = append(s.Files, entry)
	}
	sort.Slice(s.Files, func(i, j int) bool { return s.Files[i].Path < s.Files[j].Path })
	sort.Slice(s.Changes, func(i, j int) bool { return s.Changes[i].Path < s.Changes[j].Path })
	s.Issues = sortedIssues(s.Issues)
	filtered := make([]IndexEntry, 0, len(s.Index))
	for _, entry := range s.Index {
		if !r.protected(entry.Path) {
			filtered = append(filtered, entry)
		}
	}
	// Pass 1 で check-ignore を使用した場合は、Pass 2 開始用の新プロセスを
	// 終了時の HEAD・インデックス取得と並行して先行起動する（Pass 1 中の .gitignore 変更も検出可能）。
	var nextChecker *ignoreChecker
	if prestartNext && checker.used {
		nextChecker = r.newIgnoreChecker()
		nextChecker.prestart()
	}
	// 取得中のHEAD・インデックスの変化は、完全な再取得と合わせて検出する。
	endHead, endIndex, err := r.headAndIndex()
	if err != nil {
		if nextChecker != nil {
			_ = nextChecker.close()
		}
		return s, "", nil, nil, err
	}
	if endHead != s.Head || !reflect.DeepEqual(endIndex, s.Index) {
		if nextChecker != nil {
			_ = nextChecker.close()
		}
		return s, "", nil, nil, fail("snapshot_changed", "取得中にHEADまたはインデックスが変化しました。", "")
	}
	s.Index = filtered
	return s, endHead, endIndex, nextChecker, nil
}

func (r *repository) stableSnapshot(previous []Entry, needChanges bool) (snapshot, error) {
	r.progress.pass(1)
	firstChecker := r.newIgnoreChecker()
	firstChecker.prestart()
	startHead, startIndex, err := r.headAndIndex()
	if err != nil {
		_ = firstChecker.close()
		return snapshot{}, err
	}
	return r.stableSnapshotFrom(previous, needChanges, startHead, startIndex, firstChecker)
}

func (r *repository) stableSnapshotFrom(previous []Entry, needChanges bool, startHead string, startIndex []IndexEntry, firstChecker *ignoreChecker) (snapshot, error) {
	r.progress.pass(1)
	first, nextHead, nextIndex, nextChecker, err := r.collectPass(previous, needChanges, startHead, startIndex, firstChecker, true)
	if err != nil {
		if nextChecker != nil {
			_ = nextChecker.close()
		}
		return first, err
	}
	r.progress.pass(2)
	second, _, _, _, err := r.collectPass(previous, needChanges, nextHead, nextIndex, nextChecker, false)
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
