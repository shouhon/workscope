package baseline

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode/utf8"
)

type gitignoreRule struct {
	pattern  string
	negated  bool
	dirOnly  bool
	anchored bool
	// baseDir はルールが属するリポジトリ相対ディレクトリ（ルートは ""）。
	baseDir string
}

type pureIgnoreMatcher struct {
	repo        *repository
	ignoreCase  bool
	global      []gitignoreRule
	dirRules    map[string][]gitignoreRule
	loadedDirs  map[string]bool
	unsupported bool
}

func (r *repository) newPureIgnoreMatcher() *pureIgnoreMatcher {
	m := &pureIgnoreMatcher{
		repo:       r,
		ignoreCase: runtime.GOOS == "windows" || runtime.GOOS == "darwin",
		dirRules:   make(map[string][]gitignoreRule),
		loadedDirs: make(map[string]bool),
	}
	if r.gitDir == "" || r.commonDir == "" {
		m.unsupported = true
		return m
	}
	// 設定ファイル（core.ignorecase / core.excludesfile / include*）を確認する。
	excludesFile, hasExcludes, ignoreCase, hasIgnoreCase, ok := inspectGitIgnoreConfig(r.gitDir, r.commonDir)
	if !ok {
		m.unsupported = true
		return m
	}
	if hasIgnoreCase {
		m.ignoreCase = ignoreCase
	}
	// 1. グローバル除外ファイル（core.excludesFile または XDG 既定パス）
	if hasExcludes {
		if excludesFile != "" {
			if !m.loadRuleFile(excludesFile, "") {
				m.unsupported = true
				return m
			}
		}
	} else {
		for _, candidate := range defaultGlobalIgnorePaths() {
			info, err := os.Lstat(candidate)
			if err != nil {
				if os.IsNotExist(err) {
					continue
				}
				m.unsupported = true
				return m
			}
			if !info.Mode().IsRegular() {
				m.unsupported = true
				return m
			}
			if !m.loadRuleFile(candidate, "") {
				m.unsupported = true
				return m
			}
			break
		}
	}
	// 2. <commonDir>/info/exclude
	infoExclude := filepath.Join(r.commonDir, "info", "exclude")
	if info, err := os.Lstat(infoExclude); err == nil {
		if !info.Mode().IsRegular() || !m.loadRuleFile(infoExclude, "") {
			m.unsupported = true
			return m
		}
	} else if !os.IsNotExist(err) {
		m.unsupported = true
		return m
	}
	return m
}

func gitUserHomeDir() string {
	if h := os.Getenv("HOME"); h != "" {
		return h
	}
	h, _ := os.UserHomeDir()
	return h
}

func defaultGlobalIgnorePaths() []string {
	var paths []string
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
		paths = append(paths, filepath.Join(xdg, "git", "ignore"))
	}
	if home := gitUserHomeDir(); home != "" {
		paths = append(paths, filepath.Join(home, ".config", "git", "ignore"))
	}
	return paths
}

// inspectGitIgnoreConfig は標準的な gitconfig から core.excludesfile / core.ignorecase を確認する。
// include/includeIf や複雑な構文がある場合は ok=false を返して git check-ignore へ委ねる。
func inspectGitIgnoreConfig(gitDir, commonDir string) (excludesFile string, hasExcludes bool, ignoreCase bool, hasIgnoreCase bool, ok bool) {
	var files []string
	if home := gitUserHomeDir(); home != "" {
		files = append(files, filepath.Join(home, ".gitconfig"))
		if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
			files = append(files, filepath.Join(xdg, "git", "config"))
		} else {
			files = append(files, filepath.Join(home, ".config", "git", "config"))
		}
	}
	files = append(files, filepath.Join(commonDir, "config"))
	if gitDir != commonDir {
		files = append(files, filepath.Join(gitDir, "config.worktree"))
	}
	for _, path := range files {
		info, err := os.Lstat(path)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return "", false, false, false, false
		}
		if !info.Mode().IsRegular() || info.Size() > 256*1024 {
			return "", false, false, false, false
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return "", false, false, false, false
		}
		ex, hasEx, ic, hasIC, parsed := parseSimpleGitConfig(data)
		if !parsed {
			return "", false, false, false, false
		}
		if hasEx {
			excludesFile = ex
			hasExcludes = true
		}
		if hasIC {
			ignoreCase = ic
			hasIgnoreCase = true
		}
	}
	if hasExcludes && excludesFile != "" {
		resolved, resolvedOK := expandGitConfigPath(excludesFile)
		if !resolvedOK {
			return "", false, false, false, false
		}
		excludesFile = resolved
	}
	return excludesFile, hasExcludes, ignoreCase, hasIgnoreCase, true
}

func expandGitConfigPath(raw string) (string, bool) {
	if raw == "" {
		return "", true
	}
	if strings.HasPrefix(raw, "~/") || strings.HasPrefix(raw, `~\`) {
		home := gitUserHomeDir()
		if home == "" {
			return "", false
		}
		return filepath.Join(home, filepath.FromSlash(raw[2:])), true
	}
	if strings.HasPrefix(raw, "~") {
		// ~user/ 形式は Git 側へ委ねる。
		return "", false
	}
	return filepath.FromSlash(raw), true
}

func parseSimpleGitConfig(data []byte) (excludesFile string, hasExcludes bool, ignoreCase bool, hasIgnoreCase bool, ok bool) {
	section := ""
	rest := data
	for len(rest) > 0 {
		var rawLine []byte
		if idx := bytes.IndexByte(rest, '\n'); idx >= 0 {
			rawLine = rest[:idx]
			rest = rest[idx+1:]
		} else {
			rawLine = rest
			rest = nil
		}
		line := strings.TrimSpace(strings.TrimSuffix(string(rawLine), "\r"))
		if line == "" || line[0] == '#' || line[0] == ';' {
			continue
		}
		// 継続行は複雑構文としてフォールバックする。
		if strings.HasSuffix(line, `\`) {
			return "", false, false, false, false
		}
		if line[0] == '[' {
			end := strings.IndexByte(line, ']')
			if end < 0 {
				return "", false, false, false, false
			}
			header := strings.TrimSpace(line[1:end])
			// サブセクションを分離する。
			secName := header
			if sp := strings.IndexAny(header, " \t\""); sp >= 0 {
				secName = header[:sp]
			}
			section = strings.ToLower(secName)
			if section == "include" || section == "includeif" {
				return "", false, false, false, false
			}
			continue
		}
		if section != "core" {
			continue
		}
		key, val, found := strings.Cut(line, "=")
		key = strings.ToLower(strings.TrimSpace(key))
		if !found {
			if key == "ignorecase" {
				ignoreCase = true
				hasIgnoreCase = true
			}
			continue
		}
		val = stripGitConfigValue(strings.TrimSpace(val))
		switch key {
		case "excludesfile":
			excludesFile = val
			hasExcludes = true
		case "ignorecase":
			switch strings.ToLower(val) {
			case "true", "yes", "on", "1":
				ignoreCase = true
				hasIgnoreCase = true
			case "false", "no", "off", "0":
				ignoreCase = false
				hasIgnoreCase = true
			default:
				return "", false, false, false, false
			}
		}
	}
	return excludesFile, hasExcludes, ignoreCase, hasIgnoreCase, true
}

func stripGitConfigValue(val string) string {
	// 引用符内の #/; はコメントでない。簡易処理でエスケープや引用を外す。
	if len(val) >= 2 && val[0] == '"' {
		var b strings.Builder
		for i := 1; i < len(val); i++ {
			if val[i] == '\\' && i+1 < len(val) {
				i++
				b.WriteByte(val[i])
				continue
			}
			if val[i] == '"' {
				return b.String()
			}
			b.WriteByte(val[i])
		}
		return b.String()
	}
	if idx := strings.IndexAny(val, "#;"); idx >= 0 {
		val = strings.TrimSpace(val[:idx])
	}
	return val
}

func (m *pureIgnoreMatcher) loadRuleFile(path, baseDir string) bool {
	info, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return true
		}
		return false
	}
	if !info.Mode().IsRegular() {
		return false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	rules, ok := parseGitignoreBytes(data, baseDir, m.ignoreCase)
	if !ok {
		return false
	}
	if baseDir == "" {
		m.global = append(m.global, rules...)
	} else {
		m.dirRules[baseDir] = rules
	}
	return true
}

// registerDirFromRoot は BFS 走査中に開いたディレクトリの .gitignore を登録する。
// hasGitignore=false のときはファイル確認すら行わない。
func (m *pureIgnoreMatcher) registerDirFromRoot(dir string, root *os.Root, hasGitignore bool) {
	if m.unsupported {
		return
	}
	key := dir
	if key == "." {
		key = ""
	}
	m.loadedDirs[key] = true
	if !hasGitignore {
		return
	}
	info, err := root.Lstat(".gitignore")
	if err != nil {
		if os.IsNotExist(err) {
			return
		}
		m.unsupported = true
		return
	}
	if !info.Mode().IsRegular() {
		m.unsupported = true
		return
	}
	data, err := root.ReadFile(".gitignore")
	if err != nil {
		m.unsupported = true
		return
	}
	rules, ok := parseGitignoreBytes(data, key, m.ignoreCase)
	if !ok {
		m.unsupported = true
		return
	}
	m.dirRules[key] = rules
}

// ensureAncestorsLoaded は BFS 前の既知パス判定のため、必要な親階層の .gitignore を読み込む。
func (m *pureIgnoreMatcher) ensureAncestorsLoaded(rel string) {
	if m.unsupported {
		return
	}
	loadDir := func(dir string) {
		if m.loadedDirs[dir] {
			return
		}
		m.loadedDirs[dir] = true
		target := ".gitignore"
		if dir != "" {
			target = dir + "/.gitignore"
		}
		info, err := m.repo.fs.Lstat(target)
		if err != nil {
			if os.IsNotExist(err) {
				return
			}
			m.unsupported = true
			return
		}
		if !info.Mode().IsRegular() {
			m.unsupported = true
			return
		}
		data, err := m.repo.fs.ReadFile(target)
		if err != nil {
			m.unsupported = true
			return
		}
		rules, ok := parseGitignoreBytes(data, dir, m.ignoreCase)
		if !ok {
			m.unsupported = true
			return
		}
		m.dirRules[dir] = rules
	}
	loadDir("")
	for i := 0; i < len(rel); i++ {
		if rel[i] == '/' {
			loadDir(rel[:i])
			if m.unsupported {
				return
			}
		}
	}
}

func parseGitignoreBytes(data []byte, baseDir string, ignoreCase bool) ([]gitignoreRule, bool) {
	if !utf8.Valid(data) {
		return nil, false
	}
	// 先頭 UTF-8 BOM を除去する。
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	var rules []gitignoreRule
	rest := data
	for len(rest) > 0 {
		var rawLine []byte
		if idx := bytes.IndexByte(rest, '\n'); idx >= 0 {
			rawLine = rest[:idx]
			rest = rest[idx+1:]
		} else {
			rawLine = rest
			rest = nil
		}
		line := strings.TrimSuffix(string(rawLine), "\r")
		if line == "" || line[0] == '#' {
			continue
		}
		// 末尾のエスケープされていないスペースを除去する。
		line = trimTrailingUnescapedSpaces(line)
		if line == "" {
			continue
		}
		negated := false
		if line[0] == '!' {
			negated = true
			line = line[1:]
			if line == "" {
				continue
			}
		}
		// POSIX 文字クラス [:...:] や未閉鎖の [、エスケープ付きスラッシュは Git 側へフォールバックする。
		if strings.Contains(line, "[:") || strings.Contains(line, `\/`) || hasUnclosedBracket(line) {
			return nil, false
		}
		dirOnly := false
		if strings.HasSuffix(line, "/") {
			dirOnly = true
			line = strings.TrimSuffix(line, "/")
			if line == "" {
				continue
			}
		}
		anchored := strings.ContainsRune(line, '/')
		if strings.HasPrefix(line, "/") {
			line = line[1:]
			if line == "" {
				continue
			}
		}
		if ignoreCase {
			line = strings.ToLower(line)
		}
		rules = append(rules, gitignoreRule{
			pattern:  line,
			negated:  negated,
			dirOnly:  dirOnly,
			anchored: anchored,
			baseDir:  baseDir,
		})
	}
	return rules, true
}

func trimTrailingUnescapedSpaces(s string) string {
	end := len(s)
	for end > 0 && s[end-1] == ' ' {
		bs := 0
		for i := end - 2; i >= 0 && s[i] == '\\'; i-- {
			bs++
		}
		if bs%2 == 1 {
			break
		}
		end--
	}
	return s[:end]
}

func hasUnclosedBracket(p string) bool {
	inClass := false
	for i := 0; i < len(p); i++ {
		if p[i] == '\\' {
			i++
			continue
		}
		if !inClass && p[i] == '[' {
			inClass = true
			if i+1 < len(p) && (p[i+1] == '!' || p[i+1] == '^') {
				i++
			}
			if i+1 < len(p) && p[i+1] == ']' {
				i++
			}
		} else if inClass && p[i] == ']' {
			inClass = false
		}
	}
	return inClass
}

// matchQuery は check-ignore に渡すクエリ形式（ディレクトリは末尾 "/" 付き）を評価する。
// checkParents=true のときは親ディレクトリが無視されていないかも先に検査する。
func (m *pureIgnoreMatcher) matchQuery(query string, checkParents bool) (bool, bool) {
	if m.unsupported {
		return false, false
	}
	isDir := strings.HasSuffix(query, "/")
	rel := strings.TrimSuffix(query, "/")
	if rel == "" {
		return false, true
	}
	if checkParents {
		m.ensureAncestorsLoaded(rel)
		if m.unsupported {
			return false, false
		}
		// git check-ignore は末尾 "/" なしのクエリでも実体がディレクトリならディレクトリ規則を適用する。
		if !isDir {
			if info, err := m.repo.fs.Lstat(rel); err == nil && info.IsDir() && info.Mode()&os.ModeSymlink == 0 {
				isDir = true
			}
		}
		for i := 0; i < len(rel); i++ {
			if rel[i] == '/' {
				if m.matchSingle(rel[:i], true) {
					return true, true
				}
			}
		}
	}
	return m.matchSingle(rel, isDir), true
}

func (m *pureIgnoreMatcher) matchSingle(rel string, isDir bool) bool {
	evalPath := rel
	if m.ignoreCase {
		evalPath = strings.ToLower(rel)
	}
	ignored := false
	applyRules := func(rules []gitignoreRule, subPath string) {
		for _, rule := range rules {
			if rule.dirOnly && !isDir {
				continue
			}
			if ruleMatches(rule, subPath, isDir) {
				ignored = !rule.negated
			}
		}
	}
	// 1. グローバル + info/exclude
	applyRules(m.global, evalPath)
	// 2. ルート .gitignore
	if rules := m.dirRules[""]; len(rules) > 0 {
		applyRules(rules, evalPath)
	}
	// 3. 親ディレクトリ階層の .gitignore（ルート側から順に適用）
	for i := 0; i < len(rel); i++ {
		if rel[i] == '/' {
			dirKey := rel[:i]
			if rules := m.dirRules[dirKey]; len(rules) > 0 {
				subPath := rel[i+1:]
				if m.ignoreCase {
					subPath = strings.ToLower(subPath)
				}
				applyRules(rules, subPath)
			}
		}
	}
	return ignored
}

func ruleMatches(rule gitignoreRule, subPath string, isDir bool) bool {
	if !rule.anchored {
		base := subPath
		if slash := strings.LastIndexByte(subPath, '/'); slash >= 0 {
			base = subPath[slash+1:]
		}
		return wildmatch(rule.pattern, base)
	}
	if wildmatch(rule.pattern, subPath) {
		return true
	}
	// git check-ignore はディレクトリ "sub/" に対して "sub/**" も一致とみなす。
	if isDir && strings.HasSuffix(rule.pattern, "/**") {
		prefix := strings.TrimSuffix(rule.pattern, "/**")
		if prefix != "" && wildmatch(prefix, subPath) {
			return true
		}
	}
	return false
}

// wildmatch は gitignore(5) の *, ?, **, [...], \ エスケープを実装する。
// ignoreCase 時は pattern・name ともに小文字化済みで渡される。
func wildmatch(pattern, name string) bool {
	return wildmatchAt(pattern, name, 0, 0)
}

func wildmatchAt(p, s string, pi, si int) bool {
	for pi < len(p) {
		// "**" の特別扱い
		if p[pi] == '*' && pi+1 < len(p) && p[pi+1] == '*' {
			// 先頭または直前が '/'、かつ末尾または直後が '/' の場合のみ階層横断の ** として扱う。
			prevOK := pi == 0 || p[pi-1] == '/'
			after := pi + 2
			if prevOK && after == len(p) {
				// 末尾の "/**" または "**" は残りすべてに一致する。
				return true
			}
			if prevOK && p[after] == '/' {
				// "**/rest" は 0階層以上のディレクトリに一致する。
				nextP := after + 1
				if wildmatchAt(p, s, nextP, si) {
					return true
				}
				for k := si; k < len(s); k++ {
					if s[k] == '/' && wildmatchAt(p, s, nextP, k+1) {
						return true
					}
				}
				return false
			}
		}
		switch p[pi] {
		case '*':
			// 連続する '*' をまとめる（'/' は越えない）。
			for pi < len(p) && p[pi] == '*' {
				pi++
			}
			if pi == len(p) {
				return strings.IndexByte(s[si:], '/') < 0
			}
			for k := si; ; k++ {
				if wildmatchAt(p, s, pi, k) {
					return true
				}
				if k >= len(s) || s[k] == '/' {
					return false
				}
			}
		case '?':
			if si >= len(s) || s[si] == '/' {
				return false
			}
			_, w := utf8.DecodeRuneInString(s[si:])
			pi++
			si += w
		case '[':
			if si >= len(s) || s[si] == '/' {
				return false
			}
			r, w := utf8.DecodeRuneInString(s[si:])
			nextP, matched := matchCharClass(p, pi, r)
			if !matched {
				return false
			}
			pi = nextP
			si += w
		case '\\':
			pi++
			if pi >= len(p) || si >= len(s) || p[pi] != s[si] {
				return false
			}
			pi++
			si++
		default:
			if si >= len(s) || p[pi] != s[si] {
				return false
			}
			pi++
			si++
		}
	}
	return si == len(s)
}

func matchCharClass(p string, pi int, r rune) (int, bool) {
	i := pi + 1
	negate := false
	if i < len(p) && (p[i] == '!' || p[i] == '^') {
		negate = true
		i++
	}
	matched := false
	first := true
	for i < len(p) {
		if p[i] == ']' && !first {
			if negate {
				return i + 1, !matched
			}
			return i + 1, matched
		}
		first = false
		lo, next := decodeClassRune(p, i)
		i = next
		if i+1 < len(p) && p[i] == '-' && p[i+1] != ']' {
			hi, nextHi := decodeClassRune(p, i+1)
			i = nextHi
			if r >= lo && r <= hi {
				matched = true
			}
		} else if r == lo {
			matched = true
		}
	}
	return len(p), false
}

func decodeClassRune(p string, i int) (rune, int) {
	if p[i] == '\\' && i+1 < len(p) {
		i++
	}
	r, w := utf8.DecodeRuneInString(p[i:])
	return r, i + w
}

// hasGitignoreChild は ReadDir の結果に .gitignore が含まれるかを返す。
func hasGitignoreChild(children []fs.DirEntry) bool {
	for _, child := range children {
		if samePath(child.Name(), ".gitignore") {
			return true
		}
	}
	return false
}
