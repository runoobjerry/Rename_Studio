//go:build windows

package local

import (
	"errors"
	"syscall"

	"golang.org/x/sys/windows"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
)

func classifyPlatformOSError(err error) (code fault.Code, msg string, posixNum *int, winNum *int) {
	var nt windows.NTStatus
	if errors.As(err, &nt) {
		err = nt.Errno()
	}
	var errno syscall.Errno
	if !errors.As(err, &errno) {
		return "", "", nil, nil
	}

	w := int(errno)
	winNum = &w

	if errno == windows.ERROR_SHARING_VIOLATION || errno == windows.ERROR_LOCK_VIOLATION {
		p := posixEACCES
		return fault.Provider, "Local file is in use", &p, winNum
	}

	switch errno {
	case windows.ERROR_FILE_NOT_FOUND, windows.ERROR_PATH_NOT_FOUND:
		p := posixENOENT
		return fault.NotFound, "", &p, winNum
	case windows.ERROR_DIRECTORY:
		p := posixENOTDIR
		return fault.NotFound, "", &p, winNum
	case windows.ERROR_ACCESS_DENIED:
		p := posixEACCES
		return fault.PermissionDenied, "", &p, winNum
	case windows.ERROR_WRITE_PROTECT:
		p := posixEROFS
		return fault.PermissionDenied, "", &p, winNum
	case windows.ERROR_FILE_EXISTS, windows.ERROR_ALREADY_EXISTS:
		p := posixEEXIST
		return fault.RenameConflict, "", &p, winNum
	case windows.ERROR_DIR_NOT_EMPTY:
		p := posixENOTEMPTY
		return fault.RenameConflict, "", &p, winNum
	case windows.ERROR_INVALID_PARAMETER, windows.ERROR_INVALID_NAME, windows.ERROR_BAD_PATHNAME:
		p := posixEINVAL
		return fault.Validation, "", &p, winNum
	case windows.ERROR_FILENAME_EXCED_RANGE:
		p := posixENAMETOOLONG
		return fault.Validation, "", &p, winNum
	case windows.ERROR_DISK_FULL:
		p := posixENOSPC
		return fault.Provider, "", &p, winNum
	default:
		return fault.Provider, "", nil, winNum
	}
}
