package baseline

import (
	"os"
	"syscall"
)

// 読み取りでは保存用の os.Root を作らず、列挙と子のオープンに同じハンドルを使う。
func (r *repository) openStateDirectory() (stateDirectory, error) {
	parent, err := r.fs.Open(".")
	if err != nil {
		return stateDirectory{}, stateFailure("state_unreadable", "open_parent", "状態保存先の親を開けません。", stateName, err)
	}
	defer parent.Close()
	// 固定の保存先名は、保存時の os.Root と同じくWindowsの大小文字規則で探す。
	const objCaseInsensitive = 0x40
	h, status := openReadChild(parent, stateName, objCaseInsensitive, 0)
	// 開いた親の直下で名前が見つからなかった場合だけ、未作成と扱う。
	if status == statusObjectNameNotFound {
		return stateDirectory{}, nil
	}
	if int32(status) < 0 {
		return stateDirectory{}, stateFailure("state_unreadable", "open_state", "状態保存先を開けません。", stateName, stateOpenError(status))
	}
	return stateDirectory{handle: os.NewFile(uintptr(h), stateName)}, nil
}

func stateOpenError(status uint32) error {
	errno, _, _ := rtlNtStatusToDosError.Call(uintptr(status))
	return syscall.Errno(errno)
}

func (dir stateDirectory) openRecord(name string) (*os.File, error) {
	h, status := openReadChild(dir.handle, name, 0, 0)
	if int32(status) < 0 {
		return nil, stateOpenError(status)
	}
	return os.NewFile(uintptr(h), name), nil
}

func plainStateObject(info os.FileInfo, kind os.FileMode) bool {
	// Go の Mode で通常に見える再解析ポイントも、列挙・本文の読み取り前に拒否する。
	attrs, ok := info.Sys().(*syscall.Win32FileAttributeData)
	const fileAttributeDevice = 0x40
	return ok && attrs.FileAttributes&(syscall.FILE_ATTRIBUTE_REPARSE_POINT|fileAttributeDevice) == 0 && info.Mode().Type() == kind
}
