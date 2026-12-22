//go:build windows

package baseline

import (
	"encoding/hex"
	"hash"
	"os"
	"runtime"
	"strings"
	"syscall"
	"unicode/utf16"
	"unsafe"
)

var (
	ntdllRead           = syscall.NewLazyDLL("ntdll.dll")
	kernel32Read        = syscall.NewLazyDLL("kernel32.dll")
	ntCreateFileProc    = ntdllRead.NewProc("NtCreateFile")
	ntQueryInfoFileProc = ntdllRead.NewProc("NtQueryInformationFile")
	ntReadFileProc      = ntdllRead.NewProc("NtReadFile")
	ntCloseProc         = ntdllRead.NewProc("NtClose")
	getFileTypeProc     = kernel32Read.NewProc("GetFileType")
)

type ntUnicodeString struct {
	Length        uint16
	MaximumLength uint16
	Buffer        *uint16
}

type ntObjectAttributes struct {
	Length                   uint32
	RootDirectory            syscall.Handle
	ObjectName               *ntUnicodeString
	Attributes               uint32
	SecurityDescriptor       uintptr
	SecurityQualityOfService uintptr
}

type ntIOStatusBlock struct {
	Status      uintptr
	Information uintptr
}

// ntFileAllInfoHeader は Windows FILE_ALL_INFORMATION の先頭固定部（100バイト）。
// 直後のオフセット100から FileNameLength バイト分の UTF-16LE パスが続く。
type ntFileAllInfoHeader struct {
	CreationTime      int64
	LastAccessTime    int64
	LastWriteTime     int64
	ChangeTime        int64
	FileAttributes    uint32
	_                 uint32
	AllocationSize    int64
	EndOfFile         int64
	NumberOfLinks     uint32
	DeletePending     byte
	Directory         byte
	_                 uint16
	IndexNumber       int64
	EaSize            uint32
	AccessFlags       uint32
	CurrentByteOffset int64
	Mode              uint32
	Alignment         uint32
	FileNameLength    uint32
}

func queryFileAllInfo(h syscall.Handle, scratch []byte) (*ntFileAllInfoHeader, []uint16, bool) {
	const (
		fileAllInformation   = 18
		statusBufferOverflow = 0x80000005
	)
	const headerSize = int(unsafe.Offsetof(ntFileAllInfoHeader{}.FileNameLength)) + 4 // 100 bytes（構造体末尾パディングを除く）
	buf := scratch
	if len(buf) < headerSize+512 {
		buf = make([]byte, headerSize+512)
	}
	for attempt := 0; attempt < 2; attempt++ {
		var iosb ntIOStatusBlock
		st, _, _ := ntQueryInfoFileProc.Call(
			uintptr(h),
			uintptr(unsafe.Pointer(&iosb)),
			uintptr(unsafe.Pointer(&buf[0])),
			uintptr(len(buf)),
			fileAllInformation,
		)
		runtime.KeepAlive(buf)
		if int32(st) == 0 {
			hdr := (*ntFileAllInfoHeader)(unsafe.Pointer(&buf[0]))
			nameLen := int(hdr.FileNameLength)
			if nameLen == 0 || nameLen%2 != 0 || headerSize+nameLen > len(buf) {
				return nil, nil, false
			}
			u16 := unsafe.Slice((*uint16)(unsafe.Pointer(&buf[headerSize])), nameLen/2)
			return hdr, u16, true
		}
		if uint32(st) != statusBufferOverflow {
			return nil, nil, false
		}
		buf = make([]byte, 64*1024)
	}
	return nil, nil, false
}

const (
	statusObjectNameNotFound = 0xC0000034
	statusObjectPathNotFound = 0xC000003A
)

// 開いた親から一要素だけを開く。再解析ポイント自体が返るため、呼び出し側で種別を確認する。
// FILE_READ_DATA はディレクトリでは FILE_LIST_DIRECTORY。拡張属性やアクセス制御情報は要求しない。
func openReadChild(parent *os.File, target string, attributes, options uint32) (syscall.Handle, uint32) {
	const statusInvalidParameter = 0xC000000D
	if parent == nil || target == "" || target == "." || target == ".." || strings.ContainsAny(target, `/\:`) {
		return syscall.InvalidHandle, statusInvalidParameter
	}
	u16, err := syscall.UTF16FromString(target)
	if err != nil || len(u16) < 2 || len(u16) > 0xffff/2 {
		return syscall.InvalidHandle, statusInvalidParameter
	}
	us := ntUnicodeString{
		Length:        uint16((len(u16) - 1) * 2),
		MaximumLength: uint16(len(u16) * 2),
		Buffer:        &u16[0],
	}
	oa := ntObjectAttributes{
		Length:        uint32(unsafe.Sizeof(ntObjectAttributes{})),
		RootDirectory: syscall.Handle(parent.Fd()),
		ObjectName:    &us,
		Attributes:    attributes,
	}
	const (
		fileReadData              = 0x0001
		fileReadAttributes        = 0x0080
		synchronize               = 0x00100000
		fileShareAll              = syscall.FILE_SHARE_READ | syscall.FILE_SHARE_WRITE | syscall.FILE_SHARE_DELETE
		fileOpen                  = 0x00000001
		fileOpenReparsePoint      = 0x00200000
		fileSynchronousIONonAlert = 0x00000020
	)
	var h syscall.Handle
	var iosb ntIOStatusBlock
	st, _, _ := ntCreateFileProc.Call(
		uintptr(unsafe.Pointer(&h)),
		uintptr(fileReadData|fileReadAttributes|synchronize),
		uintptr(unsafe.Pointer(&oa)),
		uintptr(unsafe.Pointer(&iosb)),
		0,
		0,
		uintptr(fileShareAll),
		uintptr(fileOpen),
		uintptr(fileOpenReparsePoint|fileSynchronousIONonAlert|options),
		0,
		0,
	)
	runtime.KeepAlive(parent)
	runtime.KeepAlive(u16)
	runtime.KeepAlive(&us)
	runtime.KeepAlive(&oa)
	return h, uint32(st)
}

// readEntryFast は通常ファイルの全内容 SHA-256 と前後メタデータ・改名/削除有無を確認する。
// 通常ファイル以外の種別や特殊エラー時は handled=false を返し、従来の os.Root 経路へ安全に委ねる。
func (r *repository) readEntryFast(dir *dirHandle, target, name string, hasher hash.Hash, buf, nameBuf []byte) (Entry, bool, error) {
	const (
		fileSequentialOnly  = 0x00000004
		statusEndOfFile     = 0xC0000011
		fileTypeDisk        = 1
		fileAttributeDevice = 0x00000040
	)
	if dir == nil {
		return Entry{}, false, nil
	}
	h, code := openReadChild(dir.dirFile, target, 0, fileSequentialOnly)
	if int32(code) < 0 {
		if code == statusObjectNameNotFound || code == statusObjectPathNotFound {
			return Entry{Path: name, Kind: "missing"}, true, nil
		}
		return Entry{}, false, nil
	}
	defer ntCloseProc.Call(uintptr(h))

	ft, _, _ := getFileTypeProc.Call(uintptr(h))
	if ft != fileTypeDisk {
		return Entry{}, false, nil
	}
	beforeHdr, _, ok := queryFileAllInfo(h, nameBuf)
	if !ok {
		return Entry{}, false, nil
	}
	before := *beforeHdr
	// リンク・ジャンクション・ディレクトリ・特殊デバイスは既存の os.Root 経路で厳密処理する。
	if before.Directory != 0 || before.FileAttributes&(syscall.FILE_ATTRIBUTE_REPARSE_POINT|syscall.FILE_ATTRIBUTE_DIRECTORY|fileAttributeDevice) != 0 {
		return Entry{}, false, nil
	}
	if before.DeletePending != 0 {
		return Entry{Path: name, Kind: "file"}, true, fail("snapshot_changed", "読み取り中に対象が変化しました。", name)
	}

	hasher.Reset()
	var totalRead int64
	for {
		var riosb ntIOStatusBlock
		rst, _, _ := ntReadFileProc.Call(
			uintptr(h),
			0, 0, 0,
			uintptr(unsafe.Pointer(&riosb)),
			uintptr(unsafe.Pointer(&buf[0])),
			uintptr(len(buf)),
			0, 0,
		)
		runtime.KeepAlive(buf)
		if uint32(rst) == statusEndOfFile {
			break
		}
		if int32(rst) < 0 {
			return Entry{Path: name, Kind: "file"}, true, fail("unreadable_path", "ファイル全体を読み取れません。", name)
		}
		n := int(riosb.Information)
		if n == 0 {
			break
		}
		hasher.Write(buf[:n])
		totalRead += int64(n)
	}

	afterHdr, nameU16, ok := queryFileAllInfo(h, nameBuf)
	if !ok {
		return Entry{Path: name, Kind: "file"}, true, fail("unreadable_path", "ファイル全体を読み取れません。", name)
	}
	if before.EndOfFile != totalRead ||
		before.EndOfFile != afterHdr.EndOfFile ||
		before.LastWriteTime != afterHdr.LastWriteTime ||
		before.ChangeTime != afterHdr.ChangeTime ||
		before.FileAttributes != afterHdr.FileAttributes ||
		before.IndexNumber != afterHdr.IndexNumber ||
		afterHdr.DeletePending != 0 ||
		afterHdr.Directory != 0 {
		return Entry{Path: name, Kind: "file"}, true, fail("snapshot_changed", "読み取り中にファイルが変化しました。", name)
	}

	// 開いたハンドルの現在パス末尾が元の実名と大小文字を含めて一致するか確認し、読取中の改名を検出する。
	lastSep := -1
	for i := len(nameU16) - 1; i >= 0; i-- {
		if nameU16[i] == '\\' || nameU16[i] == '/' {
			lastSep = i
			break
		}
	}
	if string(utf16.Decode(nameU16[lastSep+1:])) != target {
		return Entry{Path: name, Kind: "file"}, true, fail("snapshot_changed", "読み取り中に対象が変化しました。", name)
	}

	var sum [32]byte
	hasher.Sum(sum[:0])
	return Entry{
		Path:   name,
		Kind:   "file",
		SHA256: hex.EncodeToString(sum[:]),
	}, true, nil
}
