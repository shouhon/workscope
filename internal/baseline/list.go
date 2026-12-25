package baseline

import (
	"errors"
	"sort"
	"time"
)

// RecordSummary は記録の選択に使う情報であり、現在の照合結果を表さない。
type RecordSummary struct {
	Task       string `json:"task"`
	Default    bool   `json:"default"`
	BaselineID string `json:"baseline_id"`
	CreatedAt  string `json:"created_at"`
	AllowCount int    `json:"allow_count"`
}

type ListResult struct {
	SchemaVersion int             `json:"schema_version"`
	Tool          string          `json:"tool"`
	Command       string          `json:"command"`
	Status        string          `json:"status"`
	Root          string          `json:"root"`
	Records       []RecordSummary `json:"records"`
	TotalCount    *int            `json:"total_count,omitempty"`
	HasMore       *bool           `json:"has_more,omitempty"`
	Issues        []Issue         `json:"issues"`
}

// List は開始記録だけを読み取り、対象ファイルとの照合は行わない。
// CurrentHeadOnly が指定された場合だけ現在のHEADを取得して絞り込む。
func List(dir string, options Options) (ListResult, int) {
	result := ListResult{SchemaVersion: SchemaVersion, Tool: "workscope", Command: "list", Status: "unknown", Records: []RecordSummary{}, Issues: []Issue{}}
	if options.Limit < 0 {
		result.Status = "invalid_arguments"
		result.Issues = append(result.Issues, Issue{Code: "invalid_arguments", Message: "--limit には1以上の整数を指定してください。"})
		return result, 64
	}
	err := func() error {
		r, err := openRepositoryWithOptions(dir, options)
		if err != nil {
			return err
		}
		defer r.fs.Close()
		result.Root = r.root
		state, err := r.existingWithCache("", nil)
		if err != nil {
			return err
		}
		records := state.records
		if options.CurrentHeadOnly {
			currentHead, err := r.head()
			if err != nil {
				return err
			}
			filtered := make([]RecordSummary, 0, len(records))
			for _, rec := range records {
				if state.verified[RecordName(rec.Task)].head == currentHead {
					filtered = append(filtered, rec)
				}
			}
			records = filtered
		}
		if options.Limit > 0 {
			sortRecordsNewestFirst(records)
			total := len(records)
			hasMore := total > options.Limit
			if hasMore {
				records = records[:options.Limit]
			}
			result.TotalCount = &total
			result.HasMore = &hasMore
		} else {
			sort.Slice(records, func(i, j int) bool { return records[i].Task < records[j].Task })
		}
		result.Records = records
		result.Status = "listed"
		return nil
	}()
	if err == nil {
		return result, 0
	}
	result.Issues = append(result.Issues, describeError(err))
	var f *failure
	if errors.As(err, &f) && f.invalid {
		result.Status = "invalid_arguments"
		return result, 64
	}
	return result, 2
}

func sortRecordsNewestFirst(records []RecordSummary) {
	times := make([]time.Time, len(records))
	for i, rec := range records {
		times[i], _ = time.Parse(time.RFC3339Nano, rec.CreatedAt)
	}
	order := make([]int, len(records))
	for i := range order {
		order[i] = i
	}
	sort.Slice(order, func(i, j int) bool {
		a, b := order[i], order[j]
		if !times[a].Equal(times[b]) {
			return times[a].After(times[b])
		}
		if records[a].Task != records[b].Task {
			return records[a].Task < records[b].Task
		}
		return records[a].BaselineID < records[b].BaselineID
	})
	sorted := make([]RecordSummary, len(records))
	for i, idx := range order {
		sorted[i] = records[idx]
	}
	copy(records, sorted)
}
