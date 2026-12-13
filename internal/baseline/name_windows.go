package baseline

import (
	"path/filepath"
	"strings"
	"syscall"
)

func actualName(path string) (string, error) {
	base := filepath.Base(path)
	if base == "" || base == "." || base == ".." || strings.ContainsAny(base, "*?") {
		return "", syscall.EINVAL
	}
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return "", err
	}
	var data syscall.Win32finddata
	handle, err := syscall.FindFirstFile(name, &data)
	if err != nil {
		return "", err
	}
	syscall.FindClose(handle)
	return syscall.UTF16ToString(data.FileName[:]), nil
}

// exactRelPath はルート相対パスの各成分がディスク上の実名と大小文字を含めて一致するか確認する。
func exactRelPath(root, name string) (bool, error) {
	prefix := root
	for _, part := range strings.Split(name, "/") {
		prefix = filepath.Join(prefix, part)
		actual, err := actualName(prefix)
		if err != nil {
			return false, err
		}
		if actual != part {
			return false, nil
		}
	}
	return true, nil
}
