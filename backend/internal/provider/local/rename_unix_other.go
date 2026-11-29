//go:build !windows && !darwin && !linux

package local

import "golang.org/x/sys/unix"

// renamePathNoOverwrite relies on renameEntry having already verified that dstPath
// does not exist (or is a validated same-entry case-only rename).
func renamePathNoOverwrite(srcPath, dstPath string, _ bool) error {
	return unix.Rename(srcPath, dstPath)
}
