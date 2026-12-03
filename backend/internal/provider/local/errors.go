package local

import (
	"errors"
	"maps"
	"os"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/storage"
)

var (
	errSymbolicLink   = errors.New("symbolic link or directory junction")
	errRenameConflict = errors.New("target filename already exists")
)

type nameValidationError struct {
	newName string
	issue   storage.NameValidationIssue
}

func (e *nameValidationError) Error() string { return e.issue.Message }

// syntheticOSError lets unit tests exercise cross-platform errno / winerror
// classification deterministically regardless of host OS.
type syntheticOSError struct {
	errno    *int
	winerror *int
	msg      string
}

func (e *syntheticOSError) Error() string {
	if e.msg != "" {
		return e.msg
	}
	return "OS diagnostic"
}

// POSIX errno constants used when classifying synthetic errors or mapping Win32 codes.
const (
	posixENOENT       = 2
	posixEPERM        = 1
	posixEACCES       = 13
	posixEEXIST       = 17
	posixENOTDIR      = 20
	posixEINVAL       = 22
	posixENOSPC       = 28
	posixEROFS        = 30
	posixENAMETOOLONG = 36
	posixENOTEMPTY    = 39
)

func classifyOSError(err error, extra map[string]any) *fault.Error {
	details := map[string]any{
		"provider_type": ProviderType,
		"errno":         nil,
	}
	maps.Copy(details, extra)

	if synth, ok := errors.AsType[*syntheticOSError](err); ok {
		if synth.errno != nil {
			details["errno"] = *synth.errno
		}
		if synth.winerror != nil {
			details["winerror"] = *synth.winerror
			if *synth.winerror == 32 || *synth.winerror == 33 {
				return &fault.Error{
					Code:    fault.Provider,
					Message: "Local file is in use",
					Details: details,
					Cause:   err,
				}
			}
		}
		code := codeForPOSIXErrno(synth.errno)
		return &fault.Error{
			Code:    code,
			Message: "Local filesystem operation failed",
			Details: details,
			Cause:   err,
		}
	}

	code, msg, posixNum, winNum := classifyPlatformOSError(err)
	if posixNum != nil {
		details["errno"] = *posixNum
	}
	if winNum != nil {
		details["winerror"] = *winNum
	}
	if code == "" {
		switch {
		case errors.Is(err, os.ErrNotExist):
			code = fault.NotFound
		case errors.Is(err, os.ErrPermission):
			code = fault.PermissionDenied
		case errors.Is(err, os.ErrExist):
			code = fault.RenameConflict
		default:
			code = fault.Provider
		}
	}
	if msg == "" {
		msg = "Local filesystem operation failed"
	}
	return &fault.Error{
		Code:    code,
		Message: msg,
		Details: details,
		Cause:   err,
	}
}

func codeForPOSIXErrno(num *int) fault.Code {
	if num == nil {
		return fault.Provider
	}
	switch *num {
	case posixENOENT, posixENOTDIR:
		return fault.NotFound
	case posixEACCES, posixEPERM, posixEROFS:
		return fault.PermissionDenied
	case posixEEXIST, posixENOTEMPTY:
		return fault.RenameConflict
	case posixEINVAL, posixENAMETOOLONG:
		return fault.Validation
	default:
		return fault.Provider
	}
}
