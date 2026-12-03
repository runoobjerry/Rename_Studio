//go:build !windows

package local

import (
	"errors"
	"syscall"

	"golang.org/x/sys/unix"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
)

func classifyPlatformOSError(err error) (code fault.Code, msg string, posixNum *int, winNum *int) {
	errno, ok := errors.AsType[syscall.Errno](err)
	if !ok {
		return "", "", nil, nil
	}

	n := int(errno)
	posixNum = &n

	switch errno {
	case unix.ENOENT, unix.ENOTDIR:
		return fault.NotFound, "", posixNum, nil
	case unix.EACCES, unix.EPERM, unix.EROFS:
		return fault.PermissionDenied, "", posixNum, nil
	case unix.EEXIST, unix.ENOTEMPTY:
		return fault.RenameConflict, "", posixNum, nil
	case unix.EINVAL, unix.ENAMETOOLONG:
		return fault.Validation, "", posixNum, nil
	default:
		return fault.Provider, "", posixNum, nil
	}
}
