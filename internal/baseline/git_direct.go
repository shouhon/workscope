package baseline

import (
	"bytes"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// resolveGitDirsDirect は Git ルート直下の .git から管理領域（gitDir / commonDir）を直接特定する。
// 通常リポジトリと worktree の標準構成だけを扱い、シンボリックリンクや特殊構成は Git に委ねる。
func resolveGitDirsDirect(root string) (gitDir, commonDir string, ok bool) {
	dotGit := filepath.Join(root, ".git")
	info, err := os.Lstat(dotGit)
	if err != nil {
		return "", "", false
	}
	switch {
	case info.Mode().Type() == os.ModeDir:
		gitDir = dotGit
	case info.Mode().IsRegular():
		raw, err := readSmallFile(dotGit, 64*1024)
		if err != nil {
			return "", "", false
		}
		line := strings.TrimRight(string(raw), "\r\n")
		if !strings.HasPrefix(line, "gitdir:") {
			return "", "", false
		}
		target := strings.TrimSpace(strings.TrimPrefix(line, "gitdir:"))
		if target == "" || strings.ContainsAny(target, "\r\n\x00") {
			return "", "", false
		}
		target = filepath.FromSlash(target)
		if !filepath.IsAbs(target) {
			target = filepath.Join(root, target)
		}
		gitDir = filepath.Clean(target)
		gInfo, err := os.Stat(gitDir)
		if err != nil || !gInfo.IsDir() {
			return "", "", false
		}
	default:
		return "", "", false
	}
	if _, err := os.Lstat(filepath.Join(gitDir, "HEAD")); err != nil {
		return "", "", false
	}
	commonDir = gitDir
	commonFile := filepath.Join(gitDir, "commondir")
	if cInfo, err := os.Lstat(commonFile); err == nil {
		if !cInfo.Mode().IsRegular() {
			return "", "", false
		}
		raw, err := readSmallFile(commonFile, 64*1024)
		if err != nil {
			return "", "", false
		}
		target := strings.TrimSpace(strings.TrimRight(string(raw), "\r\n"))
		if target == "" || strings.ContainsAny(target, "\r\n\x00") {
			return "", "", false
		}
		target = filepath.FromSlash(target)
		if !filepath.IsAbs(target) {
			target = filepath.Join(gitDir, target)
		}
		commonDir = filepath.Clean(target)
		if st, err := os.Stat(commonDir); err != nil || !st.IsDir() {
			return "", "", false
		}
	} else if !os.IsNotExist(err) {
		return "", "", false
	}
	return gitDir, commonDir, true
}

func readSmallFile(path string, maxBytes int64) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxBytes {
		return nil, os.ErrInvalid
	}
	return os.ReadFile(path)
}

func validGitRefPath(ref string) bool {
	if ref == "" || strings.HasPrefix(ref, "/") || strings.HasSuffix(ref, "/") || strings.ContainsAny(ref, "\\\x00\r\n") {
		return false
	}
	for _, part := range strings.Split(ref, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}

func isPerWorktreeRef(ref string) bool {
	if !strings.HasPrefix(ref, "refs/") {
		return true
	}
	return strings.HasPrefix(ref, "refs/bisect/") ||
		strings.HasPrefix(ref, "refs/worktree/") ||
		strings.HasPrefix(ref, "refs/rewritten/")
}

func readLooseOrPackedRef(gitDir, commonDir, ref string) (string, bool) {
	base := commonDir
	if isPerWorktreeRef(ref) {
		base = gitDir
	}
	refPath := filepath.Join(base, filepath.FromSlash(ref))
	raw, err := readSmallFile(refPath, 4096)
	if err == nil {
		return strings.TrimRight(string(raw), "\r\n"), true
	}
	if !os.IsNotExist(err) {
		return "", false
	}
	// per-worktree 参照は packed-refs に入らない。
	if isPerWorktreeRef(ref) {
		return "", false
	}
	packedPath := filepath.Join(commonDir, "packed-refs")
	pInfo, err := os.Lstat(packedPath)
	if err != nil || !pInfo.Mode().IsRegular() {
		return "", false
	}
	packed, err := os.ReadFile(packedPath)
	if err != nil {
		return "", false
	}
	rest := packed
	for len(rest) > 0 {
		var line []byte
		if idx := bytes.IndexByte(rest, '\n'); idx >= 0 {
			line = rest[:idx]
			rest = rest[idx+1:]
		} else {
			line = rest
			rest = nil
		}
		line = bytes.TrimSuffix(line, []byte{'\r'})
		if len(line) == 0 || line[0] == '#' || line[0] == '^' {
			continue
		}
		sp := bytes.IndexByte(line, ' ')
		if sp <= 0 {
			continue
		}
		oid := string(line[:sp])
		name := string(line[sp+1:])
		if name == ref && hexValue(oid, 40, 64) {
			return oid, true
		}
	}
	return "", false
}

// readHeadDirect は files バックエンドの HEAD を直接解決する。
// reftable、初回コミット前の未作成ブランチ、読取不能・形式異常時は false を返して Git へ委ねる。
func readHeadDirect(gitDir, commonDir string) (string, bool) {
	if gitDir == "" || commonDir == "" {
		return "", false
	}
	if _, err := os.Lstat(filepath.Join(commonDir, "reftable")); err == nil {
		return "", false
	}
	raw, err := readSmallFile(filepath.Join(gitDir, "HEAD"), 4096)
	if err != nil {
		return "", false
	}
	cur := strings.TrimRight(string(raw), "\r\n")
	for depth := 0; depth < 5; depth++ {
		if !strings.HasPrefix(cur, "ref:") {
			break
		}
		ref := strings.TrimSpace(strings.TrimPrefix(cur, "ref:"))
		if !validGitRefPath(ref) || ref == "refs/heads/.invalid" {
			return "", false
		}
		next, ok := readLooseOrPackedRef(gitDir, commonDir, ref)
		if !ok {
			return "", false
		}
		cur = next
	}
	if !hexValue(cur, 40, 64) {
		return "", false
	}
	return cur, true
}

// readIndexDirect は .git/index（v2/v3/v4）の末尾チェックサムを検証して直接解析する。
// 未作成・破損・split-index・sparse-directory・未知形式は false を返して git ls-files へ委ねる。
func (r *repository) readIndexDirect() ([]IndexEntry, bool) {
	if r.gitDir == "" {
		return nil, false
	}
	indexPath := filepath.Join(r.gitDir, "index")
	info, err := os.Lstat(indexPath)
	if err != nil || !info.Mode().IsRegular() {
		return nil, false
	}
	data, err := os.ReadFile(indexPath)
	if err != nil {
		return nil, false
	}
	r.indexCacheMu.Lock()
	if r.lastIndexRaw != nil && bytes.Equal(data, r.lastIndexRaw) {
		cached := r.lastIndexParsed
		r.indexCacheMu.Unlock()
		return cached, true
	}
	r.indexCacheMu.Unlock()

	entries, ok := parseGitIndexBinary(data)
	if !ok {
		return nil, false
	}
	r.indexCacheMu.Lock()
	r.lastIndexRaw = data
	r.lastIndexParsed = entries
	r.indexCacheMu.Unlock()
	return entries, true
}

func parseGitIndexBinary(data []byte) ([]IndexEntry, bool) {
	if len(data) < 32 || data[0] != 'D' || data[1] != 'I' || data[2] != 'R' || data[3] != 'C' {
		return nil, false
	}
	version := binary.BigEndian.Uint32(data[4:8])
	if version < 2 || version > 4 {
		return nil, false
	}
	// 末尾の暗号学的チェックサムで SHA-1（20B）と SHA-256（32B）を判別し、途中書込・破損を拒否する。
	hashLen := 0
	sha1Sum := sha1.Sum(data[:len(data)-20])
	if bytes.Equal(sha1Sum[:], data[len(data)-20:]) {
		hashLen = 20
	} else if len(data) >= 44 {
		sha256Sum := sha256.Sum256(data[:len(data)-32])
		if bytes.Equal(sha256Sum[:], data[len(data)-32:]) {
			hashLen = 32
		}
	}
	if hashLen == 0 {
		return nil, false
	}
	bodyEnd := len(data) - hashLen
	count := binary.BigEndian.Uint32(data[8:12])
	minEntry := 42 + hashLen
	if uint64(count)*uint64(minEntry) > uint64(bodyEnd-12) {
		return nil, false
	}
	entries := make([]IndexEntry, 0, count)
	off := 12
	var prevName string
	for i := uint32(0); i < count; i++ {
		if off+minEntry > bodyEnd {
			return nil, false
		}
		mode := binary.BigEndian.Uint32(data[off+24 : off+28])
		var modeStr string
		switch mode {
		case 0100644:
			modeStr = "100644"
		case 0100755:
			modeStr = "100755"
		case 0120000:
			modeStr = "120000"
		case 0160000:
			modeStr = "160000"
		default:
			// sparse directory (040000) 等は Git 側へ委ねる。
			return nil, false
		}
		oid := hex.EncodeToString(data[off+40 : off+40+hashLen])
		flags := binary.BigEndian.Uint16(data[off+40+hashLen : off+42+hashLen])
		stage := int((flags >> 12) & 0x3)
		extended := (flags & 0x4000) != 0
		nameStart := off + minEntry
		if extended {
			if version < 3 || nameStart+2 > bodyEnd {
				return nil, false
			}
			nameStart += 2
		}
		var name string
		if version == 4 {
			stripLen, nextPos, ok := decodeGitVarint(data[nameStart:bodyEnd])
			if !ok || stripLen > uint64(len(prevName)) {
				return nil, false
			}
			p := nameStart + nextPos
			nul := bytes.IndexByte(data[p:bodyEnd], 0)
			if nul < 0 {
				return nil, false
			}
			suffix := data[p : p+nul]
			if stripLen == uint64(len(prevName)) {
				name = string(suffix)
			} else {
				name = prevName[:len(prevName)-int(stripLen)] + string(suffix)
			}
			prevName = name
			off = p + nul + 1
		} else {
			nul := bytes.IndexByte(data[nameStart:bodyEnd], 0)
			if nul < 0 {
				return nil, false
			}
			name = string(data[nameStart : nameStart+nul])
			entryLen := (nameStart + nul + 1) - off
			pad := (8 - (entryLen % 8)) % 8
			off += entryLen + pad
			if off > bodyEnd {
				return nil, false
			}
		}
		if !utf8.ValidString(name) || !validGitPath(name) {
			return nil, false
		}
		entries = append(entries, IndexEntry{Path: name, Mode: modeStr, Object: oid, Stage: stage})
	}
	// 末尾拡張を検査し、split-index (link) や sparse-directory (sdir) があれば Git へ委ねる。
	for off < bodyEnd {
		if off+8 > bodyEnd {
			return nil, false
		}
		sig := string(data[off : off+4])
		if sig == "link" || sig == "sdir" {
			return nil, false
		}
		extSize := binary.BigEndian.Uint32(data[off+4 : off+8])
		nextOff := uint64(off) + 8 + uint64(extSize)
		if nextOff > uint64(bodyEnd) {
			return nil, false
		}
		off = int(nextOff)
	}
	if off != bodyEnd {
		return nil, false
	}
	return entries, true
}

func decodeGitVarint(buf []byte) (uint64, int, bool) {
	if len(buf) == 0 {
		return 0, 0, false
	}
	c := buf[0]
	val := uint64(c & 0x7f)
	i := 1
	for c&0x80 != 0 {
		if i >= len(buf) || i >= 10 {
			return 0, 0, false
		}
		val++
		c = buf[i]
		i++
		if val > (^uint64(0))>>7 {
			return 0, 0, false
		}
		val = (val << 7) | uint64(c&0x7f)
	}
	return val, i, true
}

// formatGitMode は検証用ヘルパー（テスト用）。
func formatGitMode(mode uint32) string {
	return fmt.Sprintf("%06o", mode)
}
