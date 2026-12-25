package baseline

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	"io"
	"strings"
	"time"
)

// validateRecordStream は選択対象外の開始記録を構造体割り当て・リフレクションなしで高速検証し、
// RecordSummary と開始時 HEAD だけを取り出す。未知形式・履歴付き・キー順不同など通常形以外は handled=false を返し、
// 既存の json.Decoder + validRecord へ安全にフォールバックする。
func (r *repository) validateRecordStream(data []byte, expectedName string) (RecordSummary, string, bool) {
	dec := jsontext.NewDecoder(bytes.NewReader(data))
	tok, err := dec.ReadToken()
	if err != nil || tok.Kind() != '{' {
		return RecordSummary{}, "", false
	}

	validPath := func(name string) bool {
		return validGitPath(name) && !strings.ContainsRune(name, 0) && !r.protected(name)
	}

	var (
		seenSchema      bool
		seenTool        bool
		seenID          bool
		seenTask        bool
		seenRoot        bool
		seenCreatedAt   bool
		seenHead        bool
		seenAllow       bool
		seenCoverage    bool
		seenPreexisting bool
		seenFiles       bool
		seenIndex       bool

		id         string
		task       string
		createdAt  string
		head       string
		allowCount int
		filePaths  []string
	)

	for dec.PeekKind() != '}' {
		kTok, err := dec.ReadToken()
		if err != nil || kTok.Kind() != '"' {
			return RecordSummary{}, "", false
		}
		switch kTok.String() {
		case "schema_version":
			if seenSchema {
				return RecordSummary{}, "", false
			}
			vTok, err := dec.ReadToken()
			if err != nil || vTok.Kind() != '0' || vTok.String() != "1" {
				return RecordSummary{}, "", false
			}
			seenSchema = true
		case "tool":
			if seenTool {
				return RecordSummary{}, "", false
			}
			vTok, err := dec.ReadToken()
			if err != nil || vTok.Kind() != '"' || vTok.String() != "workscope" {
				return RecordSummary{}, "", false
			}
			seenTool = true
		case "baseline_id":
			if seenID {
				return RecordSummary{}, "", false
			}
			vTok, err := dec.ReadToken()
			if err != nil || vTok.Kind() != '"' {
				return RecordSummary{}, "", false
			}
			id = vTok.String()
			if !hexValue(id, 32) {
				return RecordSummary{}, "", false
			}
			seenID = true
		case "task":
			if seenTask {
				return RecordSummary{}, "", false
			}
			vTok, err := dec.ReadToken()
			if err != nil || vTok.Kind() != '"' {
				return RecordSummary{}, "", false
			}
			task = vTok.String()
			seenTask = true
		case "root":
			if seenRoot {
				return RecordSummary{}, "", false
			}
			vTok, err := dec.ReadToken()
			if err != nil || vTok.Kind() != '"' || vTok.String() != r.root {
				return RecordSummary{}, "", false
			}
			seenRoot = true
		case "created_at":
			if seenCreatedAt {
				return RecordSummary{}, "", false
			}
			vTok, err := dec.ReadToken()
			if err != nil || vTok.Kind() != '"' {
				return RecordSummary{}, "", false
			}
			createdAt = vTok.String()
			if _, err := time.Parse(time.RFC3339Nano, createdAt); err != nil {
				return RecordSummary{}, "", false
			}
			seenCreatedAt = true
		case "head":
			if seenHead {
				return RecordSummary{}, "", false
			}
			vTok, err := dec.ReadToken()
			if err != nil || vTok.Kind() != '"' {
				return RecordSummary{}, "", false
			}
			head = vTok.String()
			if head != "" && !hexValue(head, 40, 64) {
				return RecordSummary{}, "", false
			}
			seenHead = true
		case "allow":
			if seenAllow {
				return RecordSummary{}, "", false
			}
			n, ok := validateAllowStream(dec, validPath)
			if !ok {
				return RecordSummary{}, "", false
			}
			allowCount = n
			seenAllow = true
		case "coverage":
			if seenCoverage || !validateDefaultCoverageStream(dec) {
				return RecordSummary{}, "", false
			}
			seenCoverage = true
		case "preexisting_changes":
			if seenPreexisting || !validatePreexistingStream(dec, validPath) {
				return RecordSummary{}, "", false
			}
			seenPreexisting = true
		case "files":
			if seenFiles {
				return RecordSummary{}, "", false
			}
			paths, ok := validateFilesStream(dec, validPath)
			if !ok {
				return RecordSummary{}, "", false
			}
			filePaths = paths
			seenFiles = true
		case "index":
			if seenIndex || !seenFiles || !validateIndexStream(dec, validPath, filePaths) {
				return RecordSummary{}, "", false
			}
			seenIndex = true
		default:
			// initial_allow / scope_extensions や未知キーは既存の厳密デコーダへ委ねる。
			return RecordSummary{}, "", false
		}
	}

	if tok, err := dec.ReadToken(); err != nil || tok.Kind() != '}' {
		return RecordSummary{}, "", false
	}
	if _, err := dec.ReadToken(); err != io.EOF {
		return RecordSummary{}, "", false
	}
	if !seenSchema || !seenTool || !seenID || !seenRoot || !seenCreatedAt || !seenAllow || !seenCoverage || !seenPreexisting || !seenFiles || !seenIndex {
		return RecordSummary{}, "", false
	}
	if !validTask(task) || RecordName(task) != expectedName {
		return RecordSummary{}, "", false
	}
	return RecordSummary{
		Task:       task,
		Default:    task == "",
		BaselineID: id,
		CreatedAt:  createdAt,
		AllowCount: allowCount,
	}, head, true
}

func validateAllowStream(dec *jsontext.Decoder, validPath func(string) bool) (int, bool) {
	tok, err := dec.ReadToken()
	if err != nil || tok.Kind() != '[' {
		return 0, false
	}
	seen := make(map[string]bool, 4)
	count := 0
	for dec.PeekKind() != ']' {
		tok, err := dec.ReadToken()
		if err != nil || tok.Kind() != '{' {
			return 0, false
		}
		var path, kind string
		var gotPath, gotKind bool
		for dec.PeekKind() != '}' {
			kTok, err := dec.ReadToken()
			if err != nil || kTok.Kind() != '"' {
				return 0, false
			}
			key := kTok.String()
			vTok, err := dec.ReadToken()
			if err != nil || vTok.Kind() != '"' {
				return 0, false
			}
			switch key {
			case "path":
				if gotPath {
					return 0, false
				}
				path = vTok.String()
				gotPath = true
			case "kind":
				if gotKind {
					return 0, false
				}
				kind = vTok.String()
				gotKind = true
			default:
				return 0, false
			}
		}
		if tok, err := dec.ReadToken(); err != nil || tok.Kind() != '}' {
			return 0, false
		}
		if (!validPath(path) && !(path == "." && kind == "directory")) || seen[pathKey(path)] || (kind != "file" && kind != "directory" && kind != "future") {
			return 0, false
		}
		seen[pathKey(path)] = true
		count++
	}
	if tok, err := dec.ReadToken(); err != nil || tok.Kind() != ']' || count == 0 {
		return 0, false
	}
	return count, true
}

func validateDefaultCoverageStream(dec *jsontext.Decoder) bool {
	tok, err := dec.ReadToken()
	if err != nil || tok.Kind() != '{' {
		return false
	}
	want := DefaultCoverage()
	var gotInc, gotExc, gotSub, gotComp bool
	for dec.PeekKind() != '}' {
		kTok, err := dec.ReadToken()
		if err != nil || kTok.Kind() != '"' {
			return false
		}
		switch kTok.String() {
		case "included":
			if gotInc || !matchStringArrayStream(dec, want.Included) {
				return false
			}
			gotInc = true
		case "excluded":
			if gotExc || !matchStringArrayStream(dec, want.Excluded) {
				return false
			}
			gotExc = true
		case "submodules":
			if gotSub || !matchStringArrayStream(dec, want.Submodules) {
				return false
			}
			gotSub = true
		case "complete":
			if gotComp {
				return false
			}
			vTok, err := dec.ReadToken()
			if err != nil || vTok.Kind() != 't' {
				return false
			}
			gotComp = true
		default:
			return false
		}
	}
	if tok, err := dec.ReadToken(); err != nil || tok.Kind() != '}' {
		return false
	}
	return gotInc && gotExc && gotSub && gotComp
}

func matchStringArrayStream(dec *jsontext.Decoder, want []string) bool {
	tok, err := dec.ReadToken()
	if err != nil || tok.Kind() != '[' {
		return false
	}
	idx := 0
	for dec.PeekKind() != ']' {
		if idx >= len(want) {
			return false
		}
		vTok, err := dec.ReadToken()
		if err != nil || vTok.Kind() != '"' || vTok.String() != want[idx] {
			return false
		}
		idx++
	}
	if tok, err := dec.ReadToken(); err != nil || tok.Kind() != ']' {
		return false
	}
	return idx == len(want)
}

func validatePreexistingStream(dec *jsontext.Decoder, validPath func(string) bool) bool {
	tok, err := dec.ReadToken()
	if err != nil || tok.Kind() != '[' {
		return false
	}
	prevPath := ""
	first := true
	for dec.PeekKind() != ']' {
		tok, err := dec.ReadToken()
		if err != nil || tok.Kind() != '{' {
			return false
		}
		var path, status string
		var gotPath, gotStatus bool
		for dec.PeekKind() != '}' {
			kTok, err := dec.ReadToken()
			if err != nil || kTok.Kind() != '"' {
				return false
			}
			key := kTok.String()
			vTok, err := dec.ReadToken()
			if err != nil || vTok.Kind() != '"' {
				return false
			}
			switch key {
			case "path":
				if gotPath {
					return false
				}
				path = vTok.String()
				gotPath = true
			case "status":
				if gotStatus {
					return false
				}
				status = vTok.String()
				gotStatus = true
			default:
				return false
			}
		}
		if tok, err := dec.ReadToken(); err != nil || tok.Kind() != '}' {
			return false
		}
		if !validPath(path) || (!first && prevPath >= path) {
			return false
		}
		if status != "??" && (len(status) != 2 || status == "  " || strings.Trim(status, " MADUT") != "") {
			return false
		}
		prevPath = path
		first = false
	}
	tok, err = dec.ReadToken()
	return err == nil && tok.Kind() == ']'
}

func validateFilesStream(dec *jsontext.Decoder, validPath func(string) bool) ([]string, bool) {
	tok, err := dec.ReadToken()
	if err != nil || tok.Kind() != '[' {
		return nil, false
	}
	paths := make([]string, 0, 256)
	prevPath := ""
	first := true
	for dec.PeekKind() != ']' {
		tok, err := dec.ReadToken()
		if err != nil || tok.Kind() != '{' {
			return nil, false
		}
		var path, kind, sum, target string
		var gotPath, gotKind, gotSHA, gotTarget bool
		for dec.PeekKind() != '}' {
			kTok, err := dec.ReadToken()
			if err != nil || kTok.Kind() != '"' {
				return nil, false
			}
			key := kTok.String()
			vTok, err := dec.ReadToken()
			if err != nil || vTok.Kind() != '"' {
				return nil, false
			}
			switch key {
			case "path":
				if gotPath {
					return nil, false
				}
				path = vTok.String()
				gotPath = true
			case "kind":
				if gotKind {
					return nil, false
				}
				kind = vTok.String()
				gotKind = true
			case "sha256":
				if gotSHA {
					return nil, false
				}
				sum = vTok.String()
				gotSHA = true
			case "target":
				if gotTarget {
					return nil, false
				}
				target = vTok.String()
				gotTarget = true
			default:
				return nil, false
			}
		}
		if tok, err := dec.ReadToken(); err != nil || tok.Kind() != '}' {
			return nil, false
		}
		if !validPath(path) || (!first && prevPath >= path) {
			return nil, false
		}
		switch kind {
		case "file":
			if !hexValue(sum, 64) || target != "" {
				return nil, false
			}
		case "symlink":
			h := sha256.Sum256([]byte(target))
			if sum != hex.EncodeToString(h[:]) {
				return nil, false
			}
		case "directory", "missing":
			if sum != "" || target != "" {
				return nil, false
			}
		default:
			return nil, false
		}
		paths = append(paths, path)
		prevPath = path
		first = false
	}
	tok, err = dec.ReadToken()
	if err != nil || tok.Kind() != ']' {
		return nil, false
	}
	return paths, true
}

func validateIndexStream(dec *jsontext.Decoder, validPath func(string) bool, filePaths []string) bool {
	tok, err := dec.ReadToken()
	if err != nil || tok.Kind() != '[' {
		return false
	}
	fileIdx := 0
	prevPath := ""
	prevStage := 0
	first := true
	for dec.PeekKind() != ']' {
		tok, err := dec.ReadToken()
		if err != nil || tok.Kind() != '{' {
			return false
		}
		var path, mode, obj string
		var stage int64
		var gotPath, gotMode, gotObj, gotStage bool
		for dec.PeekKind() != '}' {
			kTok, err := dec.ReadToken()
			if err != nil || kTok.Kind() != '"' {
				return false
			}
			switch kTok.String() {
			case "path":
				if gotPath {
					return false
				}
				vTok, err := dec.ReadToken()
				if err != nil || vTok.Kind() != '"' {
					return false
				}
				path = vTok.String()
				gotPath = true
			case "mode":
				if gotMode {
					return false
				}
				vTok, err := dec.ReadToken()
				if err != nil || vTok.Kind() != '"' {
					return false
				}
				mode = vTok.String()
				gotMode = true
			case "object":
				if gotObj {
					return false
				}
				vTok, err := dec.ReadToken()
				if err != nil || vTok.Kind() != '"' {
					return false
				}
				obj = vTok.String()
				gotObj = true
			case "stage":
				if gotStage {
					return false
				}
				vTok, err := dec.ReadToken()
				if err != nil || vTok.Kind() != '0' {
					return false
				}
				rawStage := vTok.String()
				if len(rawStage) != 1 || rawStage[0] < '0' || rawStage[0] > '3' {
					return false
				}
				stage = int64(rawStage[0] - '0')
				gotStage = true
			default:
				return false
			}
		}
		if tok, err := dec.ReadToken(); err != nil || tok.Kind() != '}' {
			return false
		}
		if !validPath(path) || !hexValue(obj, 40, 64) || stage < 0 || stage > 3 || (mode != "100644" && mode != "100755" && mode != "120000") {
			return false
		}
		if !first {
			if prevPath > path || (prevPath == path && prevStage >= int(stage)) {
				return false
			}
		}
		for fileIdx < len(filePaths) && filePaths[fileIdx] < path {
			fileIdx++
		}
		if fileIdx >= len(filePaths) || filePaths[fileIdx] != path {
			return false
		}
		prevPath = path
		prevStage = int(stage)
		first = false
	}
	tok, err = dec.ReadToken()
	return err == nil && tok.Kind() == ']'
}
