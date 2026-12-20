//go:build !windows

package baseline

import "hash"

func (r *repository) readEntryFast(dir *dirHandle, target, name string, hasher hash.Hash, buf, nameBuf []byte) (Entry, bool, error) {
	return Entry{}, false, nil
}
