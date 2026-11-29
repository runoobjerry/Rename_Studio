//go:build darwin

package local

import (
	"errors"

	"golang.org/x/sys/unix"
)

func renamePathNoOverwrite(srcPath, dstPath string, caseOnly bool) error {
	if caseOnly {
		// On case-insensitive APFS/HFS+, RENAME_EXCL rejects same-entry case-only
		// renames with EEXIST. Caller already verified same inode and no distinct hard link.
		return unix.Rename(srcPath, dstPath)
	}
	err := unix.RenamexNp(srcPath, dstPath, unix.RENAME_EXCL)
	if err == nil {
		return nil
	}
	if errors.Is(err, unix.ENOTSUP) {
		// Fallback for non-APFS/HFS+ mounted volumes (e.g. exFAT/SMB) that do not support RENAME_EXCL.
		// Caller already verified target does not exist via Lstat.
		return unix.Rename(srcPath, dstPath)
	}
	return err
}
