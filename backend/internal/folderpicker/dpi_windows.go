//go:build windows

package folderpicker

import (
	"context"
	"runtime"
	"sync"
	"syscall"

	"golang.org/x/sys/windows"
)

const (
	dpiAwarenessContextPerMonitorAware   = ^uintptr(3) + 1
	dpiAwarenessContextPerMonitorAwareV2 = ^uintptr(4) + 1

	winSFalse syscall.Errno = 1
)

var (
	user32DPI = windows.NewLazySystemDLL("user32.dll")

	procSetProcessDpiAwarenessContext = user32DPI.NewProc("SetProcessDpiAwarenessContext")
	procSetThreadDpiAwarenessContext  = user32DPI.NewProc("SetThreadDpiAwarenessContext")

	hiDPIOnce sync.Once
)

// EnableProcessHiDPI configures Per-Monitor V2 DPI awareness for the backend
// process on Windows so native shell dialogs render crisply without bitmap scaling.
func EnableProcessHiDPI() {
	hiDPIOnce.Do(enableProcessHiDPI)
}

func enableProcessHiDPI() {
	if procSetProcessDpiAwarenessContext.Find() != nil {
		return
	}
	for _, ctx := range []uintptr{
		dpiAwarenessContextPerMonitorAwareV2,
		dpiAwarenessContextPerMonitorAware,
	} {
		r1, _, _ := procSetProcessDpiAwarenessContext.Call(ctx)
		if r1 != 0 {
			return
		}
	}
}

func setThreadPerMonitorV2() uintptr {
	if procSetThreadDpiAwarenessContext.Find() != nil {
		return 0
	}
	for _, ctx := range []uintptr{
		dpiAwarenessContextPerMonitorAwareV2,
		dpiAwarenessContextPerMonitorAware,
	} {
		prev, _, _ := procSetThreadDpiAwarenessContext.Call(ctx)
		if prev != 0 {
			return prev
		}
	}
	return 0
}

func restoreThreadDpiAwareness(prev uintptr) {
	if prev != 0 && procSetThreadDpiAwarenessContext.Find() == nil {
		_, _, _ = procSetThreadDpiAwarenessContext.Call(prev)
	}
}

// runWithNativePicker isolates the dialog on a dedicated STA COM thread with
// Per-Monitor V2 DPI awareness so IFileOpenDialog is not marshaled onto COM's
// DPI-unaware Host STA thread when zenity initializes MTA.
func runWithNativePicker(_ context.Context, fn func() (string, error)) (string, error) {
	EnableProcessHiDPI()

	type result struct {
		path string
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()

		prevDPI := setThreadPerMonitorV2()
		defer restoreThreadDpiAwareness(prevDPI)

		comErr := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED|windows.COINIT_DISABLE_OLE1DDE)
		if comErr == nil || comErr == winSFalse {
			defer windows.CoUninitialize()
		}

		p, err := fn()
		ch <- result{path: p, err: err}
	}()

	res := <-ch
	return res.path, res.err
}
