package baseline

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestValidateRecordStreamParityAndRejection(t *testing.T) {
	t.Parallel()
	dir := repo(t)
	r, err := openRepository(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer r.fs.Close()

	hash := strings.Repeat("a", 64)
	obj := strings.Repeat("b", 40)
	linkTarget := "target.txt"
	linkSum := sha256.Sum256([]byte(linkTarget))

	validRec := Record{
		SchemaVersion: SchemaVersion,
		Tool:          "workscope",
		ID:            strings.Repeat("1", 32),
		Task:          "作業A",
		Root:          r.root,
		CreatedAt:     time.Now().UTC().Format(time.RFC3339Nano),
		Head:          obj,
		Allow:         []Allowed{{Path: "tracked.txt", Kind: "file"}},
		Coverage:      DefaultCoverage(),
		PreexistingChanges: []GitChange{
			{Path: "tracked.txt", Status: " M"},
		},
		Files: []Entry{
			{Path: "link.txt", Kind: "symlink", SHA256: hex.EncodeToString(linkSum[:]), Target: linkTarget},
			{Path: "tracked.txt", Kind: "file", SHA256: hash},
		},
		Index: []IndexEntry{
			{Path: "tracked.txt", Mode: "100644", Object: obj, Stage: 0},
		},
	}
	raw, err := json.Marshal(validRec)
	if err != nil {
		t.Fatal(err)
	}

	name := RecordName(validRec.Task)
	summary, head, ok := r.validateRecordStream(raw, name)
	if !ok {
		t.Fatal("正常な記録を validateRecordStream が受理しませんでした")
	}
	if head != validRec.Head {
		t.Fatalf("head 不一致: got=%q want=%q", head, validRec.Head)
	}
	wantSummary := RecordSummary{
		Task:       validRec.Task,
		Default:    false,
		BaselineID: validRec.ID,
		CreatedAt:  validRec.CreatedAt,
		AllowCount: 1,
	}
	if summary != wantSummary {
		t.Fatalf("summary 不一致: got=%+v want=%+v", summary, wantSummary)
	}

	otherRootRec := validRec
	otherRootRec.Root = r.root + "-other"
	otherRootRaw, err := json.Marshal(otherRootRec)
	if err != nil {
		t.Fatal(err)
	}

	// 破損・不正ケースはいずれも validateRecordStream で受理しないこと。
	badCases := []struct {
		name string
		data []byte
		file string
	}{
		{"タスク名不一致", raw, recordName},
		{"末尾ゴミ", append(append([]byte{}, raw...), []byte("{}")...), name},
		{"未知フィールド", []byte(strings.Replace(string(raw), `"tool":"workscope"`, `"tool":"workscope","extra":1`, 1)), name},
		{"files欠落null", []byte(strings.Replace(string(raw), `"files":[`, `"files":null,"x":[`, 1)), name},
		{"indexに未存在パス", []byte(strings.Replace(string(raw), `"index":[{"path":"tracked.txt"`, `"index":[{"path":"other.txt"`, 1)), name},
		{"別ルート", otherRootRaw, name},
		{"不正hex", []byte(strings.Replace(string(raw), hash, strings.Repeat("Z", 64), 1)), name},
	}
	for _, tc := range badCases {
		if _, _, ok := r.validateRecordStream(tc.data, tc.file); ok {
			t.Errorf("不正ケース %q を受理しました", tc.name)
		}
	}
}
