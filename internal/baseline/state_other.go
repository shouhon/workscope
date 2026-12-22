//go:build !windows

package baseline

import (
	"errors"
	"io/fs"
	"os"
)

func (r *repository) openStateDirectory() (stateDirectory, error) {
	info, err := r.fs.Lstat(stateName)
	if errors.Is(err, fs.ErrNotExist) {
		return stateDirectory{}, nil
	}
	if err != nil {
		return stateDirectory{}, stateFailure("state_unreadable", "stat_state", "状態保存先を参照できません。", stateName, err)
	}
	if info.Mode().Type() != os.ModeDir {
		return stateDirectory{}, fail("foreign_state", ".workscope が通常の専用ディレクトリではありません。", stateName)
	}
	root, err := r.fs.OpenRoot(stateName)
	if err != nil {
		return stateDirectory{}, stateFailure("state_unreadable", "open_state", "状態保存先を開けません。", stateName, err)
	}
	handle, err := root.Open(".")
	if err != nil {
		root.Close()
		return stateDirectory{}, stateFailure("state_unreadable", "open_identity", "状態保存先の実体を開けません。", stateName, err)
	}
	return stateDirectory{root: root, handle: handle}, nil
}

func (dir stateDirectory) openRecord(name string) (*os.File, error) {
	return dir.root.Open(name)
}

func plainStateObject(info os.FileInfo, kind os.FileMode) bool {
	return info.Mode().Type() == kind
}
