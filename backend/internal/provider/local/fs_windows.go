//go:build windows

package local

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/storage"
)

type osFSOps struct{}

const winShareAll = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE

func (osFSOps) listDir(rootPath string, relParts []string) ([]entryStat, error) {
	dirPath, st, err := resolveWindowsPath(rootPath, relParts)
	if err != nil {
		return nil, err
	}
	if !st.IsDir {
		return nil, windows.ERROR_DIRECTORY
	}

	path, err := windows.UTF16PtrFromString(toExtendedLengthPath(dirPath))
	if err != nil {
		return nil, err
	}
	handle, err := windows.CreateFile(
		path,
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
	dir := os.NewFile(uintptr(handle), dirPath)
	defer dir.Close()

	infos, err := dir.Readdir(-1)
	if err != nil {
		return nil, err
	}

	entries := make([]entryStat, 0, len(infos))
	for _, info := range infos {
		attrs := info.Sys().(*syscall.Win32FileAttributeData).FileAttributes
		isLink := false
		if attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
			itemPath, err := windows.UTF16PtrFromString(toExtendedLengthPath(filepath.Join(dirPath, info.Name())))
			if err != nil {
				return nil, err
			}
			isLink, err = isWindowsReparseLink(itemPath)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return nil, err
			}
		}
		entries = append(entries, entryStat{
			Name:    info.Name(),
			IsDir:   !isLink && attrs&windows.FILE_ATTRIBUTE_DIRECTORY != 0,
			IsLink:  isLink,
			Size:    info.Size(),
			ModTime: info.ModTime().UTC(),
		})
	}
	return entries, nil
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
		isLink, err = isWindowsReparseLink(p)
		if err != nil {
			return entryStat{}, err
		}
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

// isWindowsReparseLink distinguishes symlinks and junctions from other reparse points.
func isWindowsReparseLink(path *uint16) (bool, error) {
	var data windows.Win32finddata
	handle, err := windows.FindFirstFile(path, &data)
	if err != nil {
		return false, err
	}
	_ = windows.FindClose(handle)
	return data.Reserved0 == windows.IO_REPARSE_TAG_SYMLINK || data.Reserved0 == windows.IO_REPARSE_TAG_MOUNT_POINT, nil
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
