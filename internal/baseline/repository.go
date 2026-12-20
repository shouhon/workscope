package baseline

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"
)

type repository struct {
	root            string
	gitDir          string
	commonDir       string
	fs              *os.Root
	excluded        []string
	progress        *progress
	options         Options
	indexCacheMu    sync.Mutex
	lastIndexRaw    []byte
	lastIndexParsed []IndexEntry
}

func workerLimit(items int) int {
	limit := runtime.NumCPU()
	if limit < 4 {
		limit = 4
	}
	if limit > 24 {
		limit = 24
	}
	if items < limit {
		return items
	}
	return limit
}

func git(dir string, input []byte, args ...string) ([]byte, error) {
	return gitWithProgress(dir, input, nil, args...)
}

func (r *repository) git(input []byte, args ...string) ([]byte, error) {
	return gitWithOptions(r.root, input, r.progress, r.options, args...)
}

func gitWithProgress(dir string, input []byte, progress *progress, args ...string) ([]byte, error) {
	return gitWithOptions(dir, input, progress, Options{}, args...)
}

func newGitCommand(dir string, options Options, args ...string) (*exec.Cmd, gitContext) {
	base := []string{"--no-optional-locks", "-C", dir, "-c", "core.fsmonitor=false", "-c", "core.untrackedCache=false"}
	if options.TrustRepository != "" {
		// 既存の広い信頼指定も、この実行では明示した1件だけに絞る。
		base = append(base, "-c", "safe.directory=", "-c", "safe.directory="+filepath.ToSlash(options.TrustRepository))
	}
	cmd := exec.Command("git", append(base, args...)...)
	diagnostic := gitContext{executable: cmd.Path, directory: dir, trusted: options.TrustRepository != ""}
	if cmd.Err != nil {
		diagnostic.executable = ""
	}
	// 呼出元のGIT_DIRや代替インデックスで、別の作業領域を記録しない。
	for _, value := range os.Environ() {
		key, _, _ := strings.Cut(value, "=")
		if !strings.HasPrefix(strings.ToUpper(key), "GIT_") {
			cmd.Env = append(cmd.Env, value)
		} else {
			diagnostic.omit(key)
		}
	}
	// Gitの診断語句を、呼出元の表示言語に依存せず分類する。
	cmd.Env = append(cmd.Env, "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0", "LC_ALL=C", "LANGUAGE=C")
	return cmd, diagnostic
}

func gitWithOptions(dir string, input []byte, progress *progress, options Options, args ...string) ([]byte, error) {
	defer progress.git(args)()
	cmd, diagnostic := newGitCommand(dir, options, args...)
	cmd.Stdin = bytes.NewReader(input)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return out, &gitError{cause: err, operation: gitOperation(args), stderr: safeGitStderr(stderr.String()), category: classifyGitError(err, stderr.String()), context: diagnostic}
	}
	return out, err
}

func gitLine(dir string, progress *progress, options Options, args ...string) (string, error) {
	out, err := gitWithOptions(dir, nil, progress, options, args...)
	if err != nil {
		return "", err
	}
	if !utf8.Valid(out) || !bytes.HasSuffix(out, []byte{'\n'}) {
		return "", fmt.Errorf("Git出力の形式が不正です。失敗したGit操作: %s", gitOperation(args))
	}
	return strings.TrimSuffix(strings.TrimSuffix(string(out), "\n"), "\r"), nil
}

func gitLines(dir string, progress *progress, options Options, expected int, args ...string) ([]string, error) {
	out, err := gitWithOptions(dir, nil, progress, options, args...)
	if err != nil {
		return nil, err
	}
	if !utf8.Valid(out) || !bytes.HasSuffix(out, []byte{'\n'}) {
		return nil, fmt.Errorf("Git出力の形式が不正です。失敗したGit操作: %s", gitOperation(args))
	}
	raw := strings.Split(strings.TrimSuffix(string(out), "\n"), "\n")
	if len(raw) != expected {
		return nil, fmt.Errorf("Git出力の形式が不正です。失敗したGit操作: %s", gitOperation(args))
	}
	for i := range raw {
		raw[i] = strings.TrimSuffix(raw[i], "\r")
	}
	return raw, nil
}

func openRepository(dir string, observers ...*progress) (*repository, error) {
	return openRepositoryWithOptions(dir, Options{}, observers...)
}

func openRepositoryWithOptions(dir string, options Options, observers ...*progress) (*repository, error) {
	var progress *progress
	if len(observers) != 0 {
		progress = observers[0]
	}
	if name := options.TrustRepository; name != "" {
		trusted, err := resolveTrustRepository(name)
		if err != nil {
			return nil, err
		}
		options.TrustRepository = trusted
	}
	root, rootErr := gitLine(dir, progress, options, "rev-parse", "--show-toplevel")
	if rootErr != nil {
		return nil, failGit("git_failed", "Gitの作業ディレクトリを特定できません。", rootErr)
	}
	gitRoot := root
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		if options.TrustRepository != "" {
			return nil, unreadableTrustRepository("Gitルートの実体解決", gitRoot, err, false)
		}
		return nil, fail("root_unreadable", "Gitルートの実体を確認できません。", "")
	}
	root, err = filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	if options.TrustRepository != "" {
		trusted, trustErr := trustRepositoryIdentity(options.TrustRepository, "指定先")
		if trustErr != nil {
			return nil, trustErr
		}
		actual, rootErr := trustRepositoryIdentity(root, "Gitルート")
		if rootErr != nil {
			return nil, rootErr
		}
		if !os.SameFile(trusted, actual) {
			return nil, &failure{invalid: true, issue: trustRepositoryIssue("trust_repository_mismatch", "--trust-repository の指定先と現在のGitルートの実体が一致しません。対象の作業ツリーのルートを指定してください。", "Gitルートとの実体照合", "実体の不一致", options.TrustRepository)}
		}
	}
	fs, err := os.OpenRoot(root)
	if err != nil {
		if options.TrustRepository != "" {
			return nil, unreadableTrustRepository("Gitルートを開く", root, err, false)
		}
		return nil, fail("root_unreadable", "Gitルートを開けません。", "")
	}
	r := &repository{root: root, fs: fs, excluded: []string{".workscope"}, progress: progress, options: options}
	var gitDirs []string
	if gd, cd, ok := resolveGitDirsDirect(root); ok {
		gitDirs = []string{gd, cd}
	} else {
		var gitDirsErr error
		gitDirs, gitDirsErr = gitLines(dir, nil, options, 2, "rev-parse", "--path-format=absolute", "--absolute-git-dir", "--git-common-dir")
		if gitDirsErr != nil {
			fs.Close()
			return nil, failGit("git_metadata_unreadable", "Gitの管理領域を特定できません。", gitDirsErr)
		}
	}
	resolvedDirs := make([]string, len(gitDirs))
	for i, name := range gitDirs {
		name, err = filepath.EvalSymlinks(name)
		if err != nil {
			fs.Close()
			return nil, fail("git_metadata_unreadable", "Gitの管理領域の実体を確認できません。", "")
		}
		if abs, absErr := filepath.Abs(name); absErr == nil {
			name = abs
		}
		resolvedDirs[i] = name
		if rel, err := filepath.Rel(root, name); err == nil && filepath.IsLocal(rel) {
			r.excluded = append(r.excluded, filepath.ToSlash(rel))
		}
	}
	if len(resolvedDirs) == 2 {
		r.gitDir = resolvedDirs[0]
		r.commonDir = resolvedDirs[1]
	}
	return r, nil
}

func (r *repository) headAndIndex() (string, []IndexEntry, error) {
	head, headOK := readHeadDirect(r.gitDir, r.commonDir)
	idx, idxOK := r.readIndexDirect()
	if headOK && idxOK {
		return head, idx, nil
	}
	if headOK {
		idx, err := r.indexGit()
		if err != nil {
			return "", nil, err
		}
		return head, idx, nil
	}
	if idxOK {
		head, err := r.headGit()
		if err != nil {
			return "", nil, err
		}
		return head, idx, nil
	}
	var (
		headErr error
		idxErr  error
		wg      sync.WaitGroup
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		head, headErr = r.headGit()
	}()
	go func() {
		defer wg.Done()
		idx, idxErr = r.indexGit()
	}()
	wg.Wait()
	if headErr != nil {
		return "", nil, headErr
	}
	if idxErr != nil {
		return "", nil, idxErr
	}
	return head, idx, nil
}

func (r *repository) head() (string, error) {
	if head, ok := readHeadDirect(r.gitDir, r.commonDir); ok {
		return head, nil
	}
	return r.headGit()
}

func (r *repository) headGit() (string, error) {
	head, err := gitLine(r.root, r.progress, r.options, "rev-parse", "--verify", "HEAD")
	if err == nil {
		return head, nil
	}
	// コミットがまだないブランチだけは空のHEADとして扱う。
	ref, symErr := gitLine(r.root, r.progress, r.options, "symbolic-ref", "-q", "HEAD")
	if symErr != nil {
		return "", failGit("head_unreadable", "HEADを読み取れません。", errors.Join(err, symErr))
	}
	_, refErr := r.git(nil, "show-ref", "--verify", "--quiet", ref)
	var e *exec.ExitError
	if errors.As(refErr, &e) && e.ExitCode() == 1 {
		return "", nil
	}
	if refErr != nil {
		return "", failGit("head_unreadable", "HEADを読み取れません。", errors.Join(err, refErr))
	}
	return "", failGit("head_unreadable", "HEADを読み取れません。", err)
}

func splitNUL(data []byte) ([]string, error) {
	if len(data) == 0 {
		return []string{}, nil
	}
	if data[len(data)-1] != 0 || !utf8.Valid(data) {
		return nil, fmt.Errorf("NUL区切りのGit出力が不正です")
	}
	return strings.Split(string(data[:len(data)-1]), "\x00"), nil
}

func (r *repository) index() ([]IndexEntry, error) {
	if entries, ok := r.readIndexDirect(); ok {
		return entries, nil
	}
	return r.indexGit()
}

func (r *repository) indexGit() ([]IndexEntry, error) {
	data, err := r.git(nil, "ls-files", "--stage", "-z")
	if err != nil {
		return nil, failGit("index_unreadable", "インデックスを読み取れません。", err)
	}
	return parseIndex(data)
}

func parseIndex(data []byte) ([]IndexEntry, error) {
	rows, err := splitNUL(data)
	if err != nil {
		return nil, err
	}
	entries := make([]IndexEntry, 0, len(rows))
	for _, row := range rows {
		meta, name, ok := strings.Cut(row, "\t")
		fields := strings.Fields(meta)
		if !ok || len(fields) != 3 || !validGitPath(name) {
			return nil, fmt.Errorf("インデックスの形式が不正です")
		}
		stage, err := strconv.Atoi(fields[2])
		if err != nil || stage < 0 || stage > 3 {
			return nil, fmt.Errorf("インデックスの段階が不正です")
		}
		entries = append(entries, IndexEntry{name, fields[0], fields[1], stage})
	}
	return entries, nil
}

func parseStatus(data []byte) ([]GitChange, error) {
	rows, err := splitNUL(data)
	if err != nil {
		return nil, err
	}
	changes := make([]GitChange, 0, len(rows))
	for _, row := range rows {
		if len(row) < 4 || row[2] != ' ' || !validGitPath(row[3:]) || strings.ContainsAny(row[:2], "RC") {
			return nil, fmt.Errorf("Git状態の形式が不正です")
		}
		changes = append(changes, GitChange{row[3:], row[:2]})
	}
	return changes, nil
}

func validGitPath(name string) bool {
	if name == "" || name == "." || strings.IndexByte(name, '\\') >= 0 || strings.IndexByte(name, ':') >= 0 {
		return false
	}
	// 通常パスはアロケーションなしで検証し、予約名候補や特殊形だけ filepath 側へ委ねる。
	rest := name
	for {
		i := strings.IndexByte(rest, '/')
		part := rest
		if i >= 0 {
			part = rest[:i]
		}
		if part == "" || part == "." || part == ".." {
			return false
		}
		if runtime.GOOS == "windows" {
			base := part
			if dot := strings.IndexByte(base, '.'); dot >= 0 {
				base = base[:dot]
			}
			if len(base) == 3 || len(base) == 4 {
				switch base[0] {
				case 'c', 'C', 'p', 'P', 'a', 'A', 'n', 'N', 'l', 'L':
					return filepath.IsLocal(filepath.FromSlash(name)) && filepath.ToSlash(filepath.Clean(filepath.FromSlash(name))) == name
				}
			}
		}
		if i < 0 {
			break
		}
		rest = rest[i+1:]
	}
	return true
}

type ignoreChecker struct {
	repo       *repository
	pure       *pureIgnoreMatcher
	args       []string
	cmd        *exec.Cmd
	diagnostic gitContext
	stdin      io.WriteCloser
	stdout     *bufio.Reader
	stderr     bytes.Buffer
	startOnce  sync.Once
	startWG    sync.WaitGroup
	startErr   error
	started    bool
	used       bool
	closed     bool
}

func (r *repository) newIgnoreChecker() *ignoreChecker {
	return &ignoreChecker{
		repo: r,
		pure: r.newPureIgnoreMatcher(),
		args: []string{"check-ignore", "--no-index", "-v", "-n", "-z", "--stdin"},
	}
}

func (c *ignoreChecker) prestart() {
	if c.pure != nil && !c.pure.unsupported {
		return
	}
	c.startWG.Add(1)
	go func() {
		defer c.startWG.Done()
		_ = c.start()
	}()
}

func (c *ignoreChecker) registerDir(dir string, root *os.Root, hasGitignore bool) {
	if c.pure != nil && !c.pure.unsupported {
		c.pure.registerDirFromRoot(dir, root, hasGitignore)
	}
}

func (c *ignoreChecker) start() error {
	c.startOnce.Do(func() {
		cmd, diagnostic := newGitCommand(c.repo.root, c.repo.options, c.args...)
		stdin, err := cmd.StdinPipe()
		if err != nil {
			c.startErr = failGit("ignore_unreadable", "Gitの無視設定を確認できません。", &gitError{cause: err, operation: gitOperation(c.args), stderr: safeGitStderr(""), category: classifyGitError(err, ""), context: diagnostic})
			return
		}
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			stdin.Close()
			c.startErr = failGit("ignore_unreadable", "Gitの無視設定を確認できません。", &gitError{cause: err, operation: gitOperation(c.args), stderr: safeGitStderr(""), category: classifyGitError(err, ""), context: diagnostic})
			return
		}
		cmd.Stderr = &c.stderr
		if err := cmd.Start(); err != nil {
			c.startErr = failGit("ignore_unreadable", "Gitの無視設定を確認できません。", &gitError{cause: err, operation: gitOperation(c.args), stderr: safeGitStderr(c.stderr.String()), category: classifyGitError(err, c.stderr.String()), context: diagnostic})
			return
		}
		c.cmd = cmd
		c.diagnostic = diagnostic
		c.stdin = stdin
		c.stdout = bufio.NewReaderSize(stdout, 64*1024)
		c.started = true
	})
	return c.startErr
}

func readNULField(r *bufio.Reader) (string, error) {
	b, err := r.ReadBytes(0)
	if err != nil {
		return "", err
	}
	b = b[:len(b)-1]
	if !utf8.Valid(b) {
		return "", fmt.Errorf("NUL区切りのGit出力が不正です")
	}
	return string(b), nil
}

func (c *ignoreChecker) check(names []string) (map[string]bool, error) {
	return c.checkWithParents(names, true)
}

func (c *ignoreChecker) checkBFS(names []string) (map[string]bool, error) {
	return c.checkWithParents(names, false)
}

func (c *ignoreChecker) checkWithParents(names []string, checkParents bool) (map[string]bool, error) {
	ignored := map[string]bool{}
	if len(names) == 0 {
		return ignored, nil
	}
	if c.pure != nil && !c.pure.unsupported {
		allOK := true
		for _, n := range names {
			matched, ok := c.pure.matchQuery(n, checkParents)
			if !ok {
				allOK = false
				break
			}
			if matched {
				ignored[n] = true
			}
		}
		if allOK {
			return ignored, nil
		}
		// フォールバック時は結果マップを初期化して git check-ignore で再評価する。
		clear(ignored)
	}
	c.used = true
	// 進捗表示の操作名は既存の契約を維持する。
	defer c.repo.progress.git([]string{"check-ignore", "--no-index", "-z", "--stdin"})()
	if err := c.start(); err != nil {
		return nil, err
	}
	var totalLen int
	for _, n := range names {
		totalLen += len(n) + 1
	}
	payload := make([]byte, 0, totalLen)
	for _, n := range names {
		payload = append(payload, n...)
		payload = append(payload, 0)
	}
	// パイプのバッファ詰まりによるデッドロックを防ぐため、書き込みと読み取りを並行する。
	writeErrCh := make(chan error, 1)
	go func() {
		_, err := c.stdin.Write(payload)
		writeErrCh <- err
	}()
	for _, expected := range names {
		source, err := readNULField(c.stdout)
		if err != nil {
			abortErr := c.abort(err)
			<-writeErrCh
			return nil, abortErr
		}
		if _, err := readNULField(c.stdout); err != nil {
			abortErr := c.abort(err)
			<-writeErrCh
			return nil, abortErr
		}
		pattern, err := readNULField(c.stdout)
		if err != nil {
			abortErr := c.abort(err)
			<-writeErrCh
			return nil, abortErr
		}
		pathname, err := readNULField(c.stdout)
		if err != nil {
			abortErr := c.abort(err)
			<-writeErrCh
			return nil, abortErr
		}
		if pathname != expected {
			abortErr := c.abort(fmt.Errorf("Git出力の形式が不正です"))
			<-writeErrCh
			return nil, abortErr
		}
		if source != "" && !strings.HasPrefix(pattern, "!") {
			ignored[pathname] = true
		}
	}
	if err := <-writeErrCh; err != nil {
		return nil, c.abort(err)
	}
	return ignored, nil
}

func (c *ignoreChecker) abort(cause error) error {
	if !c.started || c.closed {
		return failGit("ignore_unreadable", "Gitの無視設定を確認できません。", cause)
	}
	c.closed = true
	_ = c.stdin.Close()
	if c.cmd.Process != nil {
		_ = c.cmd.Process.Kill()
	}
	waitErr := c.cmd.Wait()
	if waitErr != nil {
		var e *exec.ExitError
		if errors.As(waitErr, &e) && e.ExitCode() != 0 && e.ExitCode() != 1 {
			return failGit("ignore_unreadable", "Gitの無視設定を確認できません。", &gitError{cause: waitErr, operation: gitOperation(c.args), stderr: safeGitStderr(c.stderr.String()), category: classifyGitError(waitErr, c.stderr.String()), context: c.diagnostic})
		}
	}
	return failGit("ignore_unreadable", "Gitの無視設定を確認できません。", cause)
}

func (c *ignoreChecker) close() error {
	// prestart() が実行中なら起動完了を待ってから確実に回収する。
	c.startWG.Wait()
	if !c.started || c.closed {
		return nil
	}
	c.closed = true
	closeErr := c.stdin.Close()
	if !c.used {
		_, _ = io.Copy(io.Discard, c.stdout)
		_ = c.cmd.Wait()
		return nil
	}
	extra, readErr := c.stdout.ReadByte()
	if readErr == nil {
		_, _ = io.Copy(io.Discard, c.stdout)
		_ = c.cmd.Wait()
		return failGit("ignore_unreadable", "Gitの無視設定を確認できません。", fmt.Errorf("NUL区切りのGit出力が不正です (%q)", extra))
	}
	waitErr := c.cmd.Wait()
	var e *exec.ExitError
	if errors.As(waitErr, &e) && e.ExitCode() == 1 {
		waitErr = nil
	}
	if waitErr != nil {
		return failGit("ignore_unreadable", "Gitの無視設定を確認できません。", &gitError{cause: waitErr, operation: gitOperation(c.args), stderr: safeGitStderr(c.stderr.String()), category: classifyGitError(waitErr, c.stderr.String()), context: c.diagnostic})
	}
	if closeErr != nil {
		return failGit("ignore_unreadable", "Gitの無視設定を確認できません。", closeErr)
	}
	if readErr != io.EOF {
		return failGit("ignore_unreadable", "Gitの無視設定を確認できません。", readErr)
	}
	return nil
}

func (r *repository) ignored(names []string) (map[string]bool, error) {
	checker := r.newIgnoreChecker()
	defer checker.close()
	res, err := checker.check(names)
	if err != nil {
		return nil, err
	}
	if err := checker.close(); err != nil {
		return nil, err
	}
	return res, nil
}
