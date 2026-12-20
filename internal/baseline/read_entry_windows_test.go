//go:build windows

package baseline

import (
	"crypto/sha256"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestReadEntryFastMatchesReadEntryAtOnWindows(t *testing.T) {
	t.Parallel()
	dir := repo(t)
	write(t, dir, "empty.txt", "")
	write(t, dir, "large.bin", strings.Repeat("0123456789abcdef", 8*1024)) // 128KB
	write(t, dir, "app/[id]/日本語.txt", "角括弧と日本語")
	testGit(t, dir, "add", ".")
	commit(t, dir)

	r, err := openRepository(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer r.fs.Close()

	hasher1 := sha256.New()
	hasher2 := sha256.New()
	buf := make([]byte, 32*1024)
	nameBuf := make([]byte, 1024)

	cases := []struct {
		dirRel string
		base   string
		rel    string
	}{
		{".", "empty.txt", "empty.txt"},
		{".", "large.bin", "large.bin"},
		{"app/[id]", "日本語.txt", "app/[id]/日本語.txt"},
		{".", "missing.txt", "missing.txt"},
	}
	for _, tc := range cases {
		var subRoot *os.Root
		var own bool
		if tc.dirRel == "." {
			subRoot = r.fs
		} else {
			subRoot, err = r.fs.OpenRoot(tc.dirRel)
			if err != nil {
				t.Fatal(err)
			}
			own = true
		}
		df, err := subRoot.Open(".")
		if err != nil {
			if own {
				subRoot.Close()
			}
			t.Fatal(err)
		}
		dh := newDirHandle(subRoot, df, own)
		fast, handled, fastErr := r.readEntryFast(dh, tc.base, tc.rel, hasher1, buf, nameBuf)
		slow, slowErr := r.readEntryAt(subRoot, tc.base, tc.rel, true, hasher2, buf)
		dh.release()
		if !handled || fastErr != nil || slowErr != nil {
			t.Fatalf("%s: handled=%t fastErr=%v slowErr=%v", tc.rel, handled, fastErr, slowErr)
		}
		if fast != slow {
			t.Fatalf("%s 不一致: fast=%+v slow=%+v", tc.rel, fast, slow)
		}
	}

	// 排他ロックされたファイルは fast 経路で黙って成功させず、フォールバック後に unreadable_path となること。
	lockedPath := filepath.Join(dir, "locked.txt")
	if err := os.WriteFile(lockedPath, []byte("secret"), 0600); err != nil {
		t.Fatal(err)
	}
	u16, err := syscall.UTF16PtrFromString(lockedPath)
	if err != nil {
		t.Fatal(err)
	}
	h, err := syscall.CreateFile(u16, syscall.GENERIC_READ|syscall.GENERIC_WRITE, 0, nil, syscall.OPEN_EXISTING, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.CloseHandle(h)

	df, err := r.fs.Open(".")
	if err != nil {
		t.Fatal(err)
	}
	dh := newDirHandle(r.fs, df, false)
	_, handled, fastErr := r.readEntryFast(dh, "locked.txt", "locked.txt", hasher1, buf, nameBuf)
	dh.release()
	if handled && fastErr == nil {
		t.Fatal("排他ロック中ファイルを読み取れた扱いにしてしまいました")
	}
}
