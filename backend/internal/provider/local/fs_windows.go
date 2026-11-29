//go:build windows

package local

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/storage"
)

type osFSOps struct{}

// ntFileFullDirInfo matches Windows NT FILE_FULL_DIR_INFORMATION.
// On reparse points, EaSize carries the reparse tag.
type ntFileFullDirInfo struct {
	NextEntryOffset uint32
	FileIndex       uint32
	CreationTime    windows.Filetime
	LastAccessTime  windows.Filetime
	LastWriteTime   windows.Filetime
	ChangeTime      windows.Filetime
	EndOfFile       uint64
	AllocationSize  uint64
	FileAttributes  uint32
	FileNameLength  uint32
	EaSize          uint32
	FileName        [1]uint16
}

const (
	winShareAll = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE

	ntFileFullDirectoryInformation = 2
	ntStatusPending                = windows.NTStatus(0x00000103)

	winDirBufSize = 64 * 1024
)

var (
	ntdll                    = windows.NewLazySystemDLL("ntdll.dll")
	procNtQueryDirectoryFile = ntdll.NewProc("NtQueryDirectoryFile")

	winDirBufPool = sync.Pool{
		New: func() any {
			buf := make([]byte, winDirBufSize)
			return &buf
		},
	}
)

func (osFSOps) listDir(rootPath string, relParts []string) ([]entryStat, error) {
	dirPath, st, err := resolveWindowsPath(rootPath, relParts)
	if err != nil {
		return nil, err
	}
	if !st.IsDir {
		return nil, windows.ERROR_DIRECTORY
	}

	p, err := windows.UTF16PtrFromString(toExtendedLengthPath(dirPath))
	if err != nil {
		return nil, err
	}
	dirHandle, err := windows.CreateFile(
		p,
		windows.FILE_LIST_DIRECTORY|windows.SYNCHRONIZE,
		winShareAll,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS,
		0,
	)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(dirHandle)

	return enumWindowsDirHandle(dirHandle)
}

func (osFSOps) statEntry(rootPath string, relParts []string) (entryStat, error) {
	_, st, err := resolveWindowsPath(rootPath, relParts)
	return st, err
}

func (osFSOps) renameEntry(
	rootPath string,
	parentParts []string,
	oldName, newName string,
	validateName func(string) *storage.NameValidationIssue,
) (entryStat, bool, error) {
	parts := make([]string, 0, len(parentParts)+1)
	parts = append(parts, parentParts...)
	parts = append(parts, oldName)

	srcPath, srcStat, err := resolveWindowsPath(rootPath, parts)
	if err != nil {
		return entryStat{}, false, err
	}

	if issue := validateName(newName); issue != nil {
		return entryStat{}, false, &nameValidationError{newName: newName, issue: *issue}
	}

	if newName == oldName {
		return srcStat, true, nil
	}

	parentDir := filepath.Dir(srcPath)
	dstPath := filepath.Join(parentDir, newName)

	dstStat, dstErr := lstatWindowsPath(dstPath, true)
	if dstErr == nil {
		caseOnly, checkErr := isCaseOnlyRenameWindows(parentDir, srcPath, dstPath, oldName, newName, dstStat)
		if checkErr != nil {
			return entryStat{}, false, checkErr
		}
		if !caseOnly {
			return entryStat{}, false, errRenameConflict
		}
	} else if !errors.Is(dstErr, windows.ERROR_FILE_NOT_FOUND) && !errors.Is(dstErr, windows.ERROR_PATH_NOT_FOUND) {
		return entryStat{}, false, dstErr
	}

	fromPtr, err := windows.UTF16PtrFromString(toExtendedLengthPath(srcPath))
	if err != nil {
		return entryStat{}, false, err
	}
	toPtr, err := windows.UTF16PtrFromString(toExtendedLengthPath(dstPath))
	if err != nil {
		return entryStat{}, false, err
	}
	// MoveFileEx without MOVEFILE_REPLACE_EXISTING atomically refuses to overwrite
	// an existing target while allowing in-place case-only renames on NTFS.
	if err := windows.MoveFileEx(fromPtr, toPtr, 0); err != nil {
		return entryStat{}, false, err
	}

	// Rename succeeded in the kernel. Confirmation metadata failure yields RENAME_OUTCOME_UNKNOWN.
	afterStat, err := lstatWindowsPath(dstPath, true)
	if err != nil {
		return entryStat{}, true, err
	}
	return afterStat, true, nil
}

// resolveWindowsPath walks relParts under rootPath, rejecting symlinks and
// Windows directory junctions at every component without following links.
func resolveWindowsPath(rootPath string, relParts []string) (string, entryStat, error) {
	if len(relParts) == 0 {
		st, err := lstatWindowsPath(rootPath, false)
		if err != nil {
			return "", entryStat{}, err
		}
		if !st.IsDir {
			return "", entryStat{}, windows.ERROR_DIRECTORY
		}
		return rootPath, st, nil
	}

	cur := rootPath
	for i, seg := range relParts {
		cur = filepath.Join(cur, seg)
		st, err := lstatWindowsPath(cur, true)
		if err != nil {
			return "", entryStat{}, err
		}
		if st.IsLink {
			return "", entryStat{}, errSymbolicLink
		}
		if i < len(relParts)-1 && !st.IsDir {
			return "", entryStat{}, windows.ERROR_DIRECTORY
		}
		if i == len(relParts)-1 {
			return cur, st, nil
		}
	}
	return "", entryStat{}, windows.ERROR_FILE_NOT_FOUND
}

func lstatWindowsPath(fullPath string, checkLink bool) (entryStat, error) {
	p, err := windows.UTF16PtrFromString(toExtendedLengthPath(fullPath))
	if err != nil {
		return entryStat{}, err
	}
	var fad windows.Win32FileAttributeData
	if err := windows.GetFileAttributesEx(p, windows.GetFileExInfoStandard, (*byte)(unsafe.Pointer(&fad))); err != nil {
		return entryStat{}, err
	}

	isLink := false
	if checkLink && fad.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		var data windows.Win32finddata
		findHandle, err := windows.FindFirstFile(p, &data)
		if err != nil {
			return entryStat{}, err
		}
		_ = windows.FindClose(findHandle)
		isLink = isLinkReparseTag(data.Reserved0)
	}

	isDir := !isLink && fad.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0
	size := (int64(fad.FileSizeHigh) << 32) | int64(fad.FileSizeLow)
	modTime := time.Unix(0, fad.LastWriteTime.Nanoseconds()).UTC()
	return entryStat{
		Name:    filepath.Base(fullPath),
		IsDir:   isDir,
		IsLink:  isLink,
		Size:    size,
		ModTime: modTime,
	}, nil
}

func isLinkReparseTag(tag uint32) bool {
	return tag == windows.IO_REPARSE_TAG_SYMLINK || tag == windows.IO_REPARSE_TAG_MOUNT_POINT
}

func winFileIdentity(fullPath string) (windows.ByHandleFileInformation, error) {
	p, err := windows.UTF16PtrFromString(toExtendedLengthPath(fullPath))
	if err != nil {
		return windows.ByHandleFileInformation{}, err
	}
	h, err := windows.CreateFile(
		p,
		windows.FILE_READ_ATTRIBUTES,
		winShareAll,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS,
		0,
	)
	if err != nil {
		return windows.ByHandleFileInformation{}, err
	}
	defer windows.CloseHandle(h)

	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return windows.ByHandleFileInformation{}, err
	}
	return info, nil
}

func isCaseOnlyRenameWindows(
	parentDir, srcPath, dstPath, oldName, newName string,
	dstStat entryStat,
) (bool, error) {
	if dstStat.IsLink {
		return false, nil
	}
	foldedTarget := storage.CaseFold(newName)
	if storage.CaseFold(oldName) != foldedTarget {
		return false, nil
	}
	srcInfo, err := winFileIdentity(srcPath)
	if err != nil {
		return false, err
	}
	dstInfo, err := winFileIdentity(dstPath)
	if err != nil {
		return false, err
	}
	if !sameWindowsFile(srcInfo, dstInfo) {
		return false, nil
	}
	if dstStat.IsDir || dstInfo.NumberOfLinks <= 1 {
		return true, nil
	}
	// Two distinct hard links in a case-sensitive directory share the same file index
	// and must not overwrite each other.
	entries, err := os.ReadDir(parentDir)
	if err != nil {
		return false, err
	}
	for _, entry := range entries {
		if entry.Name() != oldName && storage.CaseFold(entry.Name()) == foldedTarget {
			return false, nil
		}
	}
	return true, nil
}

func sameWindowsFile(a, b windows.ByHandleFileInformation) bool {
	return a.VolumeSerialNumber == b.VolumeSerialNumber &&
		a.FileIndexHigh == b.FileIndexHigh &&
		a.FileIndexLow == b.FileIndexLow
}

func enumWindowsDirHandle(dirHandle windows.Handle) ([]entryStat, error) {
	bufPtr := winDirBufPool.Get().(*[]byte)
	defer winDirBufPool.Put(bufPtr)
	buf := *bufPtr

	restartScan := uint32(1)
	entries := make([]entryStat, 0)

	for {
		var iosb windows.IO_STATUS_BLOCK
		r1, _, _ := procNtQueryDirectoryFile.Call(
			uintptr(dirHandle),
			0,
			0,
			0,
			uintptr(unsafe.Pointer(&iosb)),
			uintptr(unsafe.Pointer(&buf[0])),
			uintptr(len(buf)),
			uintptr(ntFileFullDirectoryInformation),
			0, // ReturnSingleEntry = FALSE
			0, // FileName = NULL
			uintptr(restartScan),
		)
		status := windows.NTStatus(r1)
		if status == ntStatusPending {
			if _, waitErr := windows.WaitForSingleObject(dirHandle, windows.INFINITE); waitErr != nil {
				return nil, waitErr
			}
			status = iosb.Status
		}
		if status == windows.STATUS_NO_MORE_FILES {
			break
		}
		if restartScan == 1 && status == windows.STATUS_NO_SUCH_FILE {
			break
		}
		if status != 0 && !(status == windows.STATUS_BUFFER_OVERFLOW && iosb.Information > 0) {
			return nil, status.Errno()
		}

		written := min(int(iosb.Information), len(buf))
		if written == 0 {
			break
		}
		restartScan = 0

		entries = appendNTDirBatch(entries, buf[:written])
	}
	return entries, nil
}

func appendNTDirBatch(dst []entryStat, buf []byte) []entryStat {
	nameOffset := int(unsafe.Offsetof(ntFileFullDirInfo{}.FileName))

	for offset := 0; offset < len(buf); {
		if offset+nameOffset > len(buf) {
			break
		}
		info := (*ntFileFullDirInfo)(unsafe.Pointer(&buf[offset]))
		nextOffset := info.NextEntryOffset
		nameBytes := info.FileNameLength
		nameStart := offset + nameOffset

		if nameBytes > 0 && nameStart+int(nameBytes) <= len(buf) {
			nameUnits := unsafe.Slice(&info.FileName[0], int(nameBytes)/2)
			if !isDotNameUTF16(nameUnits) {
				isLink := info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 && isLinkReparseTag(info.EaSize)
				isDir := !isLink && info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0
				dst = append(dst, entryStat{
					Name:    windows.UTF16ToString(nameUnits),
					IsDir:   isDir,
					IsLink:  isLink,
					Size:    int64(info.EndOfFile),
					ModTime: time.Unix(0, info.LastWriteTime.Nanoseconds()).UTC(),
				})
			}
		}

		if nextOffset == 0 {
			break
		}
		offset += int(nextOffset)
	}
	runtime.KeepAlive(buf)
	return dst
}

func isDotNameUTF16(u []uint16) bool {
	if len(u) == 1 && u[0] == '.' {
		return true
	}
	return len(u) == 2 && u[0] == '.' && u[1] == '.'
}

func toExtendedLengthPath(p string) string {
	if strings.HasPrefix(p, `\\?\`) || strings.HasPrefix(p, `\\.\`) {
		return p
	}
	if strings.HasPrefix(p, `\\`) {
		return `\\?\UNC\` + strings.TrimPrefix(p, `\\`)
	}
	if len(p) >= 240 {
		return `\\?\` + p
	}
	return p
}
