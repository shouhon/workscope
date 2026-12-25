package baseline

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"reflect"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const stateName = ".workscope"
const recordName = "baseline.json"

// RecordName はタスクの開始記録名を返す。タスク名を直接パスとして使わない。
func RecordName(task string) string {
	if task == "" {
		return recordName
	}
	hash := sha256.Sum256([]byte(task))
	return "task-" + hex.EncodeToString(hash[:]) + ".json"
}

func validTask(task string) bool {
	return utf8.ValidString(task) && strings.TrimSpace(task) == task && !strings.ContainsAny(task, `/\`) && !strings.ContainsFunc(task, unicode.IsControl)
}

const invalidTaskMessage = "タスク名には前後の空白、パス区切り、制御文字を使えません。"

func token() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b[:])
}

func (r *repository) existing(task string) ([]byte, error) {
	selected, _, err := r.existingRecords(task)
	return selected, err
}

func (r *repository) existingWithCache(task string, cache map[string]verifiedRecord) (stateSnapshot, error) {
	state, err := r.loadStateWithCache(task, false, cache, false)
	if state.handle != nil {
		state.handle.Close()
		state.handle = nil
	}
	return state, err
}

func (r *repository) existingRecords(task string) ([]byte, []RecordSummary, error) {
	state, err := r.existingWithCache(task, nil)
	return state.data, state.records, err
}

type verifiedRecord struct {
	digest  [32]byte
	summary RecordSummary
	head    string
}

type stateSnapshot struct {
	data         []byte
	record       *Record
	sourceRecord *Record
	records      []RecordSummary
	verified     map[string]verifiedRecord
	directory    os.FileInfo
	handle       *os.File
}

// handle から一覧を一度だけ読み、保存処理が終わるまで実体を保持する。
// Windows は子も handle から直接開き、それ以外では root を使う。
type stateDirectory struct {
	root   *os.Root
	handle *os.File
}

func directoryIdentity(dir *os.Root) (os.FileInfo, error) {
	file, err := dir.Open(".")
	if err != nil {
		return nil, err
	}
	defer file.Close()
	// Windowsでも実体情報を遅延参照せず、開いたハンドルから取得する。
	return file.Stat()
}

func (r *repository) verifyStateDirectory(expected os.FileInfo) error {
	const message = "確認中に状態保存先が変化しました。"
	dir, err := r.openStateDirectory()
	if err != nil {
		return stateChanged("state_changed", "状態保存先の実体を再確認できません。", stateName, err)
	}
	if dir.handle == nil {
		return stateFailure("state_changed", "verify_state", message, stateName, fs.ErrNotExist)
	}
	if dir.root != nil {
		defer dir.root.Close()
	}
	defer dir.handle.Close()
	current, err := dir.handle.Stat()
	if err != nil {
		return stateFailure("state_changed", "verify_state", "状態保存先の実体を再確認できません。", stateName, err)
	}
	if !plainStateObject(current, os.ModeDir) || !os.SameFile(expected, current) {
		return fail("state_changed", message, stateName)
	}
	return nil
}

func (r *repository) loadState(task string, allowEmpty bool) (stateSnapshot, error) {
	return r.loadStateWithCache(task, allowEmpty, nil, true)
}

func (r *repository) loadStateWithSource(task string, allowEmpty bool, sourceTask string, decodeSource bool) (stateSnapshot, error) {
	dir, err := r.openStateDirectory()
	if err != nil || dir.handle == nil {
		return stateSnapshot{records: []RecordSummary{}}, err
	}
	return r.loadOpenedStateWithSource(dir, task, allowEmpty, nil, true, sourceTask, decodeSource)
}

func (r *repository) loadStateWithCache(task string, allowEmpty bool, cache map[string]verifiedRecord, decodeTarget bool) (stateSnapshot, error) {
	dir, err := r.openStateDirectory()
	if err != nil || dir.handle == nil {
		return stateSnapshot{records: []RecordSummary{}}, err
	}
	return r.loadOpenedState(dir, task, allowEmpty, cache, decodeTarget)
}

func (r *repository) loadOpenedState(dir stateDirectory, task string, allowEmpty bool, cache map[string]verifiedRecord, decodeTarget bool) (stateSnapshot, error) {
	return r.loadOpenedStateWithSource(dir, task, allowEmpty, cache, decodeTarget, "", false)
}

func (r *repository) loadOpenedStateWithSource(dir stateDirectory, task string, allowEmpty bool, cache map[string]verifiedRecord, decodeTarget bool, sourceTask string, decodeSource bool) (stateSnapshot, error) {
	if dir.root != nil {
		defer dir.root.Close()
	}
	// 保存までハンドルを保持し、削除後に同じ識別子が再利用されることを防ぐ。
	state := stateSnapshot{handle: dir.handle}
	var err error
	state.directory, err = dir.handle.Stat()
	if err != nil {
		return state, stateFailure("state_unreadable", "stat_identity", "状態保存先の実体を確認できません。", stateName, err)
	}
	if !plainStateObject(state.directory, os.ModeDir) {
		return state, fail("foreign_state", ".workscope が通常の専用ディレクトリではありません。", stateName)
	}
	if err := r.verifyStateDirectory(state.directory); err != nil {
		return state, err
	}
	state.data, state.record, state.sourceRecord, state.records, state.verified, err = r.readState(dir, task, false, allowEmpty, "", cache, decodeTarget, sourceTask, decodeSource)
	if err == nil {
		err = r.verifyStateDirectory(state.directory)
	}
	return state, err
}

func readRegularStateFile(dir stateDirectory, name string) ([]byte, error) {
	f, err := dir.openRecord(name)
	if err != nil {
		return nil, stateFailure("state_unreadable", "open_record", "開始記録を開けません。", stateName+"/"+name, err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, stateFailure("state_unreadable", "stat_record", "開始記録を参照できません。", stateName+"/"+name, err)
	}
	if !plainStateObject(info, 0) {
		return nil, fail("foreign_state", "workscopeの正常な開始記録を確認できません。", stateName+"/"+name)
	}
	size := info.Size()
	if size < 0 {
		size = 0
	}
	buf := make([]byte, 0, size+512)
	for {
		if len(buf) == cap(buf) {
			grown := make([]byte, len(buf), max(cap(buf)*2, 4096))
			copy(grown, buf)
			buf = grown
		}
		n, readErr := f.Read(buf[len(buf):cap(buf)])
		buf = buf[:len(buf)+n]
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return nil, stateFailure("state_unreadable", "read_record", "開始記録を読み取れません。", stateName+"/"+name, readErr)
		}
	}
	return buf, nil
}

// 保存時だけ、自分が作成したロックと一時ファイルを検査対象から除く。
func (r *repository) readState(dir stateDirectory, task string, locked, allowEmpty bool, temporary string, cache map[string]verifiedRecord, decodeTarget bool, sourceTask string, decodeSource bool) ([]byte, *Record, *Record, []RecordSummary, map[string]verifiedRecord, error) {
	children, err := dir.handle.ReadDir(-1)
	if err != nil {
		return nil, nil, nil, nil, nil, stateFailure("state_unreadable", "list_state", "状態保存先の一覧を読み取れません。", stateName, err)
	}
	if len(children) == 0 && !allowEmpty {
		return nil, nil, nil, nil, nil, fail("foreign_state", "既存の .workscope は空で、workscope用の開始記録を確認できません。保存先は変更していません。通常の空ディレクトリは begin --allow <対象> で利用できます。次の編集前に begin を実行し、成功を確認してください。編集後に作った記録で過去の変更を検証済みにしないでください。", stateName)
	}
	sort.Slice(children, func(i, j int) bool { return children[i].Name() < children[j].Name() })
	names := make([]string, 0, len(children))
	for _, child := range children {
		name := child.Name()
		if locked && (name == "record.lock" || name == temporary) {
			continue
		}
		if name != recordName && !(strings.HasPrefix(name, "task-") && strings.HasSuffix(name, ".json") && hexValue(strings.TrimSuffix(strings.TrimPrefix(name, "task-"), ".json"), 64)) {
			return nil, nil, nil, nil, nil, fail("foreign_state", "状態保存先に開始記録以外のファイルがあります。既存の内容を確認してください。", stateName)
		}
		if !child.Type().IsRegular() {
			return nil, nil, nil, nil, nil, fail("foreign_state", "workscopeの正常な開始記録を確認できません。", stateName+"/"+name)
		}
		names = append(names, name)
	}
	if len(names) == 0 {
		if !allowEmpty {
			return nil, nil, nil, nil, nil, fail("foreign_state", "workscopeの正常な開始記録を確認できません。", stateName)
		}
		return nil, nil, nil, []RecordSummary{}, map[string]verifiedRecord{}, nil
	}
	targetName := RecordName(task)
	sourceName := ""
	if decodeSource {
		sourceName = RecordName(sourceTask)
	}
	type itemResult struct {
		selected     []byte
		record       *Record
		sourceRecord *Record
		verified     verifiedRecord
		err          error
	}
	results := make([]itemResult, len(names))
	process := func(idx int) {
		name := names[idx]
		data, err := readRegularStateFile(dir, name)
		if err != nil {
			results[idx].err = err
			return
		}
		digest := sha256.Sum256(data)
		isTarget := decodeTarget && name == targetName
		isSource := decodeSource && name == sourceName
		if !isTarget && !isSource {
			if cached, ok := cache[name]; ok && cached.digest == digest {
				results[idx].verified = cached
				if name == targetName {
					results[idx].selected = data
				}
				return
			}
			if summary, head, ok := r.validateRecordStream(data, name); ok {
				results[idx].verified = verifiedRecord{digest: digest, summary: summary, head: head}
				if name == targetName {
					results[idx].selected = data
				}
				return
			}
		}
		var record Record
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.DisallowUnknownFields()
		err = decoder.Decode(&record)
		var extra any
		if err != nil || decoder.Decode(&extra) != io.EOF || !r.validRecord(record) || !validTask(record.Task) || RecordName(record.Task) != name {
			results[idx].err = fail("foreign_state", "開始記録の識別情報・保存形式・ルート・タスク名が一致しません。既存の記録を保護して停止します。", stateName+"/"+name)
			return
		}
		summary := RecordSummary{Task: record.Task, Default: record.Task == "", BaselineID: record.ID, CreatedAt: record.CreatedAt, AllowCount: len(record.Allow)}
		results[idx].verified = verifiedRecord{digest: digest, summary: summary, head: record.Head}
		if name == targetName {
			results[idx].selected = data
			if decodeTarget {
				recCopy := record
				results[idx].record = &recCopy
			}
		}
		if isSource {
			recCopy := record
			results[idx].sourceRecord = &recCopy
		}
	}
	workers := workerLimit(len(names))
	if workers <= 1 {
		for i := range names {
			process(i)
		}
	} else {
		jobs := make(chan int, len(names))
		for i := range names {
			jobs <- i
		}
		close(jobs)
		var wg sync.WaitGroup
		wg.Add(workers)
		for w := 0; w < workers; w++ {
			go func() {
				defer wg.Done()
				for idx := range jobs {
					process(idx)
				}
			}()
		}
		wg.Wait()
	}
	var selected []byte
	var selectedRecord *Record
	var sourceRecord *Record
	records := make([]RecordSummary, 0, len(names))
	verified := make(map[string]verifiedRecord, len(names))
	for i, res := range results {
		if res.err != nil {
			return nil, nil, nil, nil, nil, res.err
		}
		if res.selected != nil {
			selected = res.selected
			selectedRecord = res.record
		}
		if res.sourceRecord != nil {
			sourceRecord = res.sourceRecord
		}
		records = append(records, res.verified.summary)
		verified[names[i]] = res.verified
	}
	return selected, selectedRecord, sourceRecord, records, verified, nil
}

func (r *repository) save(record Record, previous stateSnapshot) error {
	created := false
	if previous.directory == nil {
		if err := r.fs.Mkdir(stateName, 0700); err != nil {
			if errors.Is(err, fs.ErrExist) {
				return fail("state_changed", "保存前に状態保存先が作成されました。既存の内容は変更しません。", stateName)
			}
			return stateFailure("save_failed", "create_state", "専用の状態保存先を作成できません。既存の内容は変更しません。", stateName, err)
		}
		created = true
	}
	info, err := r.fs.Lstat(stateName)
	if err != nil {
		return stateFailure("state_changed", "stat_state", "保存前に状態保存先を確認できません。", stateName, err)
	}
	if !plainStateObject(info, os.ModeDir) {
		return fail("state_changed", "状態保存先が変化しました。", stateName)
	}
	dir, err := r.fs.OpenRoot(stateName)
	if err != nil {
		return stateFailure("save_failed", "open_state", "保存のために状態保存先を開けません。", stateName, err)
	}
	defer dir.Close()
	identity, err := directoryIdentity(dir)
	if err != nil {
		return stateFailure("save_failed", "stat_identity", "状態保存先の実体を確認できません。", stateName, err)
	}
	if previous.directory != nil && !os.SameFile(previous.directory, identity) {
		return fail("state_changed", "状態保存先の実体が変化しました。", stateName)
	}
	if err := r.verifyStateDirectory(identity); err != nil {
		return err
	}
	// 初回保存の失敗時だけ、自分が作った同じ空ディレクトリを除去する。
	defer func() {
		if created && r.verifyStateDirectory(identity) == nil {
			r.fs.Remove(stateName)
		}
	}()
	lock, err := dir.OpenFile("record.lock", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return stateFailure("save_failed", "create_lock", "保存用のロックを作成できません。", stateName, err)
	}
	lock.Close()
	defer dir.Remove("record.lock")
	name := RecordName(record.Task)
	confirm := func(temporary string) error {
		handle, err := dir.Open(".")
		if err != nil {
			return stateFailure("state_changed", "open_identity", "保存前に状態保存先を再確認できません。", stateName, err)
		}
		defer handle.Close()
		current, _, _, records, _, err := r.readState(stateDirectory{dir, handle}, record.Task, true, len(previous.records) == 0, temporary, previous.verified, false, "", false)
		if err != nil || !bytes.Equal(current, previous.data) || len(previous.records) == 0 && len(records) != 0 {
			return stateChanged("state_changed", "保存前に開始記録か状態保存先が変化したか、読み取れなくなりました。", stateName+"/"+name, err)
		}
		return r.verifyStateDirectory(identity)
	}
	if err := confirm(""); err != nil {
		return err
	}
	temp := ".baseline-" + token() + ".tmp"
	file, err := dir.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return stateFailure("save_failed", "create_temp", "開始記録の一時ファイルを作成できません。", stateName, err)
	}
	defer dir.Remove(temp)
	defer file.Close()
	err = json.NewEncoder(file).Encode(record)
	if err == nil {
		err = file.Sync()
	}
	if err != nil {
		return stateFailure("save_failed", "write_record", "開始記録の書き込みに失敗しました。以前の記録を保持します。", stateName, err)
	}
	if err := confirm(temp); err != nil {
		return err
	}
	if previous.data == nil {
		// 新規記録は、最終確認の後に同名ファイルが作られても上書きしない。
		if err := publishNewRecord(dir, file, temp, name); err != nil {
			return stateFailure("save_failed", "publish_record", "新しい開始記録を確定できません。既存の内容は変更しません。", stateName+"/"+name, err)
		}
		if err := file.Close(); err != nil {
			return stateFailure("save_failed", "close_record", "確定した開始記録を閉じられません。保存先を確認してください。", stateName+"/"+name, err)
		}
		return r.verifyStateDirectory(identity)
	}
	// 既存ファイルを先に削除しない。置換に失敗しても以前の記録を保持する。
	if err := dir.Rename(temp, name); err != nil {
		return stateFailure("save_failed", "replace_record", "開始記録の置換に失敗しました。以前の記録を保持します。", stateName, err)
	}
	if err := file.Close(); err != nil {
		return stateFailure("save_failed", "close_record", "確定した開始記録を閉じられません。保存先を確認してください。", stateName+"/"+name, err)
	}
	return r.verifyStateDirectory(identity)
}

// Begin は現在の作業ディレクトリのGitルートに、本文を含まない開始記録を保存する。
func Begin(dir string, names []string, replace bool, task string, observers ...Observer) (Result, int) {
	return BeginWithOptions(dir, names, replace, task, Options{}, observers...)
}

// BeginWithOptions は今回だけのGit設定で開始記録を保存する。
func BeginWithOptions(dir string, names []string, replace bool, task string, options Options, observers ...Observer) (Result, int) {
	result := NewResult()
	result.Task = task
	if !validTask(task) {
		result.Status = "invalid_arguments"
		result.Coverage.Complete = false
		result.Issues = append(result.Issues, Issue{Code: "invalid_task", Message: invalidTaskMessage})
		return result, 64
	}
	hasAllowFrom := options.AllowFrom != "" || options.AllowFromDefault
	if options.AllowFrom != "" && options.AllowFromDefault {
		result.Status = "invalid_arguments"
		result.Coverage.Complete = false
		result.Issues = append(result.Issues, Issue{Code: "invalid_arguments", Message: "--allow-from と --allow-from-default は併用できません。"})
		return result, 64
	}
	if options.AllowFrom != "" && !validTask(options.AllowFrom) {
		result.Status = "invalid_arguments"
		result.Coverage.Complete = false
		result.Issues = append(result.Issues, Issue{Code: "invalid_task", Message: invalidTaskMessage})
		return result, 64
	}
	if options.Extend && hasAllowFrom {
		result.Status = "invalid_arguments"
		result.Coverage.Complete = false
		result.Issues = append(result.Issues, Issue{Code: "invalid_arguments", Message: "--extend と --allow-from / --allow-from-default は併用できません。"})
		return result, 64
	}
	if len(names) == 0 && !hasAllowFrom {
		result.Status = "invalid_arguments"
		result.Coverage.Complete = false
		result.Issues = append(result.Issues, Issue{Code: "missing_allow", Message: "--allow を1つ以上指定してください。--allow-from または --allow-from-default で既存記録の許容パスを引き継ぐこともできます。"})
		return result, 64
	}
	if options.Extend && (replace || !validReason(options.Reason)) || !options.Extend && options.Reason != "" {
		result.Status = "invalid_arguments"
		result.Coverage.Complete = false
		result.Issues = append(result.Issues, Issue{Code: "invalid_arguments", Message: "--extend には --reason で前後の空白・制御文字のない理由を指定し、--replace と併用しないでください。"})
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
		effectiveNames := names
		var allow []Allowed
		var previous stateSnapshot
		if hasAllowFrom {
			if len(names) > 0 {
				progress.stage("許容範囲の確認")
				if _, err := r.normalizeAllow(names); err != nil {
					return err
				}
			}
			sourceTask := options.AllowFrom
			if options.AllowFromDefault {
				sourceTask = ""
			}
			progress.stage("開始記録の確認")
			previous, err = r.loadStateWithSource(task, false, sourceTask, true)
			if previous.handle != nil {
				defer previous.handle.Close()
			}
			if err != nil {
				return err
			}
			if previous.sourceRecord == nil {
				return fail("baseline_missing", "許容パスを引き継ぐ参照元の開始記録がありません。workscope list で保存済みの記録を確認してください。", stateName+"/"+RecordName(sourceTask))
			}
			// 参照元からは許容パス一覧だけを取り出し、開始状態・HEAD・ハッシュ・履歴は流用しない。
			effectiveNames = make([]string, 0, len(previous.sourceRecord.Allow)+len(names))
			for _, entry := range previous.sourceRecord.Allow {
				effectiveNames = append(effectiveNames, entry.Path)
			}
			effectiveNames = append(effectiveNames, names...)
			progress.stage("許容範囲の確認")
			allow, err = r.normalizeAllow(effectiveNames)
			if err != nil {
				return err
			}
		} else {
			progress.stage("許容範囲の確認")
			allow, err = r.normalizeAllow(names)
			if err != nil {
				return err
			}
			progress.stage("開始記録の確認")
			previous, err = r.loadState(task, !options.Extend)
			if previous.handle != nil {
				defer previous.handle.Close()
			}
			if err != nil {
				return err
			}
		}
		if options.Extend {
			return r.extend(names, allow, task, options.Reason, previous, &result)
		}
		if previous.data != nil && !replace {
			return fail("baseline_exists", "開始記録が既にあります。別の作業を始める場合は --task <新しい名前> を指定してください。"+
				"同じ作業で許容範囲を追加する場合は --extend --allow <パス> --reason <理由> を使い、名前付きの記録には元の --task を付けてください。"+
				"保存済みの記録は workscope list で確認できます。開始状態を取り直す場合だけ --replace を指定してください。", stateName+"/"+RecordName(task))
		}
		snapshot, err := r.stableSnapshot(nil, true)
		if snapshot.Submodules != nil {
			result.Coverage.Submodules = snapshot.Submodules
		}
		if err != nil {
			return err
		}
		if len(snapshot.Issues) != 0 {
			return &failure{issue: snapshot.Issues[0]}
		}
		progress.stage("許容範囲の再確認")
		confirmed, err := r.normalizeAllow(effectiveNames)
		if err != nil {
			return err
		}
		if !reflect.DeepEqual(allow, confirmed) {
			return fail("snapshot_changed", "記録中に許容対象の種類や実体が変化しました。", "")
		}
		record := Record{SchemaVersion: SchemaVersion, Tool: "workscope", ID: token(), Task: task, Root: r.root, CreatedAt: time.Now().UTC().Format(time.RFC3339Nano), Head: snapshot.Head, Allow: allow, Coverage: result.Coverage, PreexistingChanges: snapshot.Changes, Files: snapshot.Files, Index: snapshot.Index}
		progress.stage("開始記録の保存")
		if err := r.save(record, previous); err != nil {
			return err
		}
		result.Status = "recorded"
		result.BaselineID = record.ID
		result.PreexistingChanges = record.PreexistingChanges
		return nil
	}()
	if err == nil {
		return result, 0
	}
	result.Coverage.Complete = false
	result.Issues = append(result.Issues, describeError(err))
	var f *failure
	if errors.As(err, &f) && f.invalid {
		result.Status = "invalid_arguments"
		return result, 64
	}
	return result, 2
}
