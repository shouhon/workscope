package baseline

import (
	"errors"
	"fmt"
	"io/fs"
	"runtime"
	"syscall"
)

// 状態保存先の診断には、OSのエラー本文や呼出元の絶対パスを含めない。
func stateFailure(code, operation, message, path string, err error) error {
	issue := Issue{Code: code, Operation: operation, Path: path}
	var errno syscall.Errno
	if errors.As(err, &errno) {
		issue.OSError = uint64(errno)
	}
	var cause, advice string
	switch {
	case runtime.GOOS == "windows" && (errno == 32 || errno == 33):
		issue.Cause, cause = "sharing_violation", "共有違反・ロック競合"
		advice = "使用中の処理が終わるまで待ってください。"
	case errors.Is(err, fs.ErrPermission):
		issue.Cause, cause = "access_denied", "アクセス拒否"
		if code == "save_failed" {
			advice = "begin には .workscope への保存権限が必要です。同じ条件で再試行しないでください。"
		} else {
			advice = "対象の読み取り・列挙が許可されているか確認してください。同じ条件で再試行しないでください。"
		}
	case errors.Is(err, fs.ErrNotExist):
		issue.Cause, cause = "not_found", "対象が存在しません"
	case errors.Is(err, fs.ErrExist):
		issue.Cause, cause = "already_exists", "既に存在します"
	case errno != 0:
		issue.Cause, cause = "other", "その他のOSエラー"
	default:
		issue.Cause, cause = "unknown", "未確認"
	}
	issue.Message = message + "（" + cause + "）" + advice
	issue.Details = fmt.Sprintf("失敗した操作: %s\n  原因区分: %s (%s)", operation, cause, issue.Cause)
	if issue.OSError != 0 {
		issue.Details += fmt.Sprintf("\n  OSエラー番号: %d", issue.OSError)
	}
	return &failure{issue: issue}
}

// 再確認時は変更の可能性を示す従来のコードと、実際に失敗した操作を両方残す。
func stateChanged(code, message, path string, err error) error {
	var f *failure
	if errors.As(err, &f) && f.issue.Operation != "" {
		issue := f.issue
		issue.Code = code
		issue.Message = message + issue.Message
		return &failure{issue: issue}
	}
	return fail(code, message, path)
}
