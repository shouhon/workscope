package baseline

import (
	"errors"
	"io/fs"
	"strings"
	"syscall"
	"testing"
)

func TestStateFailureKeepsOnlySafeDiagnosticsOnRecheck(t *testing.T) {
	t.Parallel()
	const secret = "非公開の絶対パスやエラー本文"
	for _, tc := range []struct {
		err    error
		cause  string
		number uint64
	}{
		{fs.ErrPermission, "access_denied", 0},
		{fs.ErrNotExist, "not_found", 0},
		{syscall.Errno(12345), "other", 12345},
		{errors.New(secret), "unknown", 0},
	} {
		err := stateFailure("state_unreadable", "read_record", "開始記録を読み取れません。", stateName+"/"+recordName,
			&fs.PathError{Op: secret, Path: secret, Err: tc.err})
		issue := describeError(stateChanged("baseline_changed", "再確認に失敗しました。", stateName, err))
		if issue.Code != "baseline_changed" || issue.Operation != "read_record" || issue.Cause != tc.cause ||
			issue.OSError != tc.number || !strings.Contains(issue.Details, tc.cause) || strings.Contains(issue.Message+issue.Path+issue.Details, secret) {
			t.Fatalf("再確認の診断が不正です: %+v", issue)
		}
	}
}
