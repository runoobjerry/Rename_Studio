//go:build !windows

package local

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"golang.org/x/sys/unix"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/storage"
)

type osFSOps struct{}

func (osFSOps) listDir(rootPath string, relParts []string) ([]entryStat, error) {
	dirPath, st, err := resolveUnixPath(rootPath, relParts)
	if err != nil {
		return nil, err
	}
	if uint32(st.Mode)&unix.S_IFMT != unix.S_IFDIR {
		return nil, unix.ENOTDIR
	}
	dirFD, err := unix.Open(dirPath, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	defer unix.Close(dirFD)

	return listDirFromFD(dirFD)
}

func listDirViaReadDir(dirFD int) ([]entryStat, error) {
	names, err := readDirNamesFromFD(dirFD)
	if err != nil {
		return nil, err
	}

	entries := make([]entryStat, 0, len(names))
	for _, name := range names {
		var st unix.Stat_t
		if err := unix.Fstatat(dirFD, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
			if errors.Is(err, unix.ENOENT) {
				continue
			}
			return nil, err
		}
		entries = append(entries, unixStatToEntry(name, st))
	}
	return entries, nil
}

func (osFSOps) statEntry(rootPath string, relParts []string) (entryStat, error) {
	targetPath, st, err := resolveUnixPath(rootPath, relParts)
	if err != nil {
		return entryStat{}, err
	}
	return unixStatToEntry(filepath.Base(targetPath), st), nil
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

	srcPath, srcStat, err := resolveUnixPath(rootPath, parts)
	if err != nil {
		return entryStat{}, false, err
	}

	if issue := validateName(newName); issue != nil {
		return entryStat{}, false, &nameValidationError{newName: newName, issue: *issue}
	}

	if newName == oldName {
		return unixStatToEntry(oldName, srcStat), true, nil
	}

	parentDir := filepath.Dir(srcPath)
	dstPath := filepath.Join(parentDir, newName)

	caseOnly := false
	var dstStat unix.Stat_t
	if err := unix.Lstat(dstPath, &dstStat); err == nil {
		ok, checkErr := isCaseOnlyRenameUnix(parentDir, oldName, newName, srcStat, dstStat)
		if checkErr != nil {
			return entryStat{}, false, checkErr
		}
		if !ok {
			return entryStat{}, false, errRenameConflict
		}
		caseOnly = true
	} else if !errors.Is(err, unix.ENOENT) {
		return entryStat{}, false, err
	}

	if err := renamePathNoOverwrite(srcPath, dstPath, caseOnly); err != nil {
		return entryStat{}, false, err
	}

	var afterStat unix.Stat_t
	if err := unix.Lstat(dstPath, &afterStat); err != nil {
		return entryStat{}, true, err
	}
	return unixStatToEntry(newName, afterStat), true, nil
}

// resolveUnixPath checks each path component under rootPath via Lstat,
// rejecting symlinks at every level without following links.
func resolveUnixPath(rootPath string, relParts []string) (string, unix.Stat_t, error) {
	var st unix.Stat_t
	if len(relParts) == 0 {
		if err := unix.Stat(rootPath, &st); err != nil {
			return "", st, err
		}
		return rootPath, st, nil
	}

	cur := rootPath
	for i, seg := range relParts {
		cur = filepath.Join(cur, seg)
		if err := unix.Lstat(cur, &st); err != nil {
			return "", st, err
		}
		if uint32(st.Mode)&unix.S_IFMT == unix.S_IFLNK {
			return "", st, errSymbolicLink
		}
		if i < len(relParts)-1 && uint32(st.Mode)&unix.S_IFMT != unix.S_IFDIR {
			return "", st, unix.ENOTDIR
		}
	}
	return cur, st, nil
}

func readDirNamesFromFD(dirFD int) ([]string, error) {
	dupFD, err := unix.FcntlInt(uintptr(dirFD), unix.F_DUPFD_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(dupFD), ".")
	defer f.Close()
	if _, err := unix.Seek(dupFD, 0, 0); err != nil && !errors.Is(err, unix.ESPIPE) {
		return nil, err
	}
	entries, err := f.ReadDir(-1)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names, nil
}

func isCaseOnlyRenameUnix(parentDir, oldName, newName string, srcStat, dstStat unix.Stat_t) (bool, error) {
	if uint32(dstStat.Mode)&unix.S_IFMT == unix.S_IFLNK {
		return false, nil
	}
	if srcStat.Dev != dstStat.Dev || srcStat.Ino != dstStat.Ino {
		return false, nil
	}
	isDir := uint32(dstStat.Mode)&unix.S_IFMT == unix.S_IFDIR
	foldedTarget := storage.CaseFold(newName)
	if storage.CaseFold(oldName) == foldedTarget {
		if isDir || uint64(dstStat.Nlink) <= 1 {
			return true, nil
		}
		// Separate hard links in a case-sensitive directory share the same inode.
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

	// On macOS APFS/HFS+, normalization-insensitive lookup can resolve NFD and NFC
	// spellings (e.g. "cafe\u0301.txt" vs "caf\u00e9.txt") to the exact same entry.
	if runtime.GOOS == "darwin" {
		if isDir || uint64(dstStat.Nlink) <= 1 {
			return true, nil
		}
		entries, err := os.ReadDir(parentDir)
		if err != nil {
			return false, err
		}
		for _, entry := range entries {
			if entry.Name() == oldName {
				continue
			}
			var other unix.Stat_t
			if err := unix.Lstat(filepath.Join(parentDir, entry.Name()), &other); err == nil {
				if other.Dev == srcStat.Dev && other.Ino == srcStat.Ino {
					return false, nil
				}
			}
		}
		return true, nil
	}

	return false, nil
}

func unixStatToEntry(name string, st unix.Stat_t) entryStat {
	isLink := uint32(st.Mode)&unix.S_IFMT == unix.S_IFLNK
	isDir := !isLink && uint32(st.Mode)&unix.S_IFMT == unix.S_IFDIR
	sec, nsec := st.Mtim.Unix()
	return entryStat{
		Name:    name,
		IsDir:   isDir,
		IsLink:  isLink,
		Size:    st.Size,
		ModTime: time.Unix(sec, nsec).UTC(),
	}
}
