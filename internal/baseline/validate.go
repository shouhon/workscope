package baseline

import (
	"crypto/sha256"
	"encoding/hex"
	"reflect"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

func validReason(reason string) bool {
	return reason != "" && utf8.ValidString(reason) && strings.TrimSpace(reason) == reason && !strings.ContainsFunc(reason, unicode.IsControl)
}

func hexValue(value string, sizes ...int) bool {
	matched := false
	for _, size := range sizes {
		if len(value) == size {
			matched = true
			break
		}
	}
	if !matched {
		return false
	}
	for i := 0; i < len(value); i++ {
		c := value[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

// 保存データの欠落や不正なパスを、変更なしという判定へ流さない。
func (r *repository) validRecord(record Record) bool {
	if record.Tool != "workscope" || record.SchemaVersion != SchemaVersion || !hexValue(record.ID, 32) || record.Root != r.root || len(record.Allow) == 0 || record.Files == nil || record.Index == nil || record.PreexistingChanges == nil || !reflect.DeepEqual(record.Coverage, DefaultCoverage()) {
		return false
	}
	if _, err := time.Parse(time.RFC3339Nano, record.CreatedAt); err != nil {
		return false
	}
	if record.Head != "" && !hexValue(record.Head, 40, 64) {
		return false
	}
	validPath := func(name string) bool {
		return validGitPath(name) && !strings.ContainsRune(name, 0) && !r.protected(name)
	}
	validAllow := func(allowed []Allowed) bool {
		if len(allowed) == 0 {
			return false
		}
		seen := map[string]bool{}
		for _, allow := range allowed {
			if (!validPath(allow.Path) && !(allow.Path == "." && allow.Kind == "directory")) || seen[pathKey(allow.Path)] || (allow.Kind != "file" && allow.Kind != "directory" && allow.Kind != "future") {
				return false
			}
			seen[pathKey(allow.Path)] = true
		}
		return true
	}
	if !validAllow(record.Allow) || !validScopeHistory(record, validAllow, validPath) {
		return false
	}
	for i, entry := range record.Files {
		if !validPath(entry.Path) || (i > 0 && record.Files[i-1].Path >= entry.Path) {
			return false
		}
		switch entry.Kind {
		case "file":
			if !hexValue(entry.SHA256, 64) || entry.Target != "" {
				return false
			}
		case "symlink":
			hash := sha256.Sum256([]byte(entry.Target))
			if entry.SHA256 != hex.EncodeToString(hash[:]) {
				return false
			}
		case "directory", "missing":
			if entry.SHA256 != "" || entry.Target != "" {
				return false
			}
		default:
			return false
		}
	}
	fileIdx := 0
	for i, entry := range record.Index {
		if !validPath(entry.Path) || !hexValue(entry.Object, 40, 64) || entry.Stage < 0 || entry.Stage > 3 || (entry.Mode != "100644" && entry.Mode != "100755" && entry.Mode != "120000") {
			return false
		}
		if i > 0 {
			previous := record.Index[i-1]
			if previous.Path > entry.Path || (previous.Path == entry.Path && previous.Stage >= entry.Stage) {
				return false
			}
		}
		for fileIdx < len(record.Files) && record.Files[fileIdx].Path < entry.Path {
			fileIdx++
		}
		if fileIdx >= len(record.Files) || record.Files[fileIdx].Path != entry.Path {
			return false
		}
	}
	for i, change := range record.PreexistingChanges {
		if !validPath(change.Path) || (i > 0 && record.PreexistingChanges[i-1].Path >= change.Path) {
			return false
		}
		if change.Status != "??" && (len(change.Status) != 2 || change.Status == "  " || strings.Trim(change.Status, " MADUT") != "") {
			return false
		}
	}
	return true
}

func validScopeHistory(record Record, validAllow func([]Allowed) bool, validPath func(string) bool) bool {
	if len(record.ScopeExtensions) == 0 {
		return record.InitialAllow == nil
	}
	if !validAllow(record.InitialAllow) {
		return false
	}
	allowed := append([]Allowed{}, record.InitialAllow...)
	previousTime, _ := time.Parse(time.RFC3339Nano, record.CreatedAt)
	for _, extension := range record.ScopeExtensions {
		addedAt, err := time.Parse(time.RFC3339Nano, extension.AddedAt)
		if err != nil || addedAt.Before(previousTime) || !validReason(extension.Reason) || !validAllow(extension.Allow) || extension.ChangedPaths == nil {
			return false
		}
		previousTime = addedAt
		for i, name := range extension.ChangedPaths {
			if !validPath(name) || !withinScope(name, extension.Allow) || withinScope(name, allowed) || i > 0 && extension.ChangedPaths[i-1] >= name {
				return false
			}
		}
		for _, addition := range extension.Allow {
			if withinScope(addition.Path, allowed) {
				return false
			}
			allowed = append(allowed, addition)
		}
	}
	sort.Slice(allowed, func(i, j int) bool { return allowed[i].Path < allowed[j].Path })
	return reflect.DeepEqual(allowed, record.Allow)
}
