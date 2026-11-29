//go:build linux

package local

import (
	"errors"

	"golang.org/x/sys/unix"
)

func renamePathNoOverwrite(srcPath, dstPath string, caseOnly bool) error {
	if caseOnly {
		return unix.Rename(srcPath, dstPath)
	}
	err := unix.Renameat2(unix.AT_FDCWD, srcPath, unix.AT_FDCWD, dstPath, unix.RENAME_NOREPLACE)
	if err == nil {
		return nil
	}
	if errors.Is(err, unix.EINVAL) || errors.Is(err, unix.ENOSYS) || errors.Is(err, unix.EOPNOTSUPP) {
		// Fallback for filesystems that do not support RENAME_NOREPLACE.
		// Caller already verified target does not exist via Lstat.
		return unix.Rename(srcPath, dstPath)
	}
	return err
}
