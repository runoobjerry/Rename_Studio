//go:build windows

package folderpicker

import (
	"context"
	"runtime"
	"sync"
	"syscall"
	"unsafe"

	"github.com/ncruces/zenity"
	"golang.org/x/sys/windows"
)

const (
	dpiAwarenessContextPerMonitorAware   = ^uintptr(2) // -3
	dpiAwarenessContextPerMonitorAwareV2 = ^uintptr(3) // -4

	whCallWndProcRet   = 12
	wmInitDialog       = 0x0110
	wmWindowPosChanged = 0x0047

	gwlStyle   = ^uintptr(15) // -16
	gwlExStyle = ^uintptr(19) // -20

	wsChild        = 0x40000000
	wsPopup        = 0x80000000
	wsExToolWindow = 0x00000080
	wsExAppWindow  = 0x00040000

	hwndTopmost   = ^uintptr(0) // -1
	hwndNoTopmost = ^uintptr(1) // -2

	swpNoSize = 0x0001
	swpNoMove = 0x0002
)

type cwpretStruct struct {
	Result  uintptr
	LParam  uintptr
	WParam  uintptr
	Message uint32
	Wnd     windows.HWND
}

var (
	user32 = windows.NewLazySystemDLL("user32.dll")

	procSetProcessDpiAwarenessContext = user32.NewProc("SetProcessDpiAwarenessContext")
	procSetThreadDpiAwarenessContext  = user32.NewProc("SetThreadDpiAwarenessContext")
	procCreateWindowExW               = user32.NewProc("CreateWindowExW")
	procDestroyWindow                 = user32.NewProc("DestroyWindow")
	procSetWindowsHookExW             = user32.NewProc("SetWindowsHookExW")
	procUnhookWindowsHookEx           = user32.NewProc("UnhookWindowsHookEx")
	procCallNextHookEx                = user32.NewProc("CallNextHookEx")
	procGetWindowLongW                = user32.NewProc("GetWindowLongW")
	procSetWindowLongW                = user32.NewProc("SetWindowLongW")
	procIsIconic                      = user32.NewProc("IsIconic")
	procGetWindowRect                 = user32.NewProc("GetWindowRect")
	procAttachThreadInput             = user32.NewProc("AttachThreadInput")
	procSetWindowPos                  = user32.NewProc("SetWindowPos")
	procBringWindowToTop              = user32.NewProc("BringWindowToTop")
	procSetForegroundWindow           = user32.NewProc("SetForegroundWindow")
	procSetActiveWindow               = user32.NewProc("SetActiveWindow")

	staticClassName = [...]uint16{'S', 'T', 'A', 'T', 'I', 'C', 0}

	enableProcessHiDPIOnce = sync.OnceFunc(func() {
		applyPerMonitorDPI(procSetProcessDpiAwarenessContext)
	})
	foregroundHookCB = sync.OnceValue(func() uintptr {
		return syscall.NewCallback(foregroundHookProc)
	})

	foregroundHooksMu sync.Mutex
	foregroundHooks   = make(map[uint32]*foregroundHookState)
)

// EnableProcessHiDPI configures Per-Monitor V2 DPI awareness for the backend
// process on Windows so native shell dialogs render crisply without bitmap scaling.
func EnableProcessHiDPI() {
	enableProcessHiDPIOnce()
}

func applyPerMonitorDPI(proc *windows.LazyProc) uintptr {
	if proc.Find() != nil {
		return 0
	}
	for _, ctx := range [...]uintptr{
		dpiAwarenessContextPerMonitorAwareV2,
		dpiAwarenessContextPerMonitorAware,
	} {
		if r1, _, _ := proc.Call(ctx); r1 != 0 {
			return r1
		}
	}
	return 0
}

// runWithNativePicker runs the dialog synchronously on a locked OS thread
// with STA COM, per-monitor DPI awareness, and a temporary hidden owner window.
func runWithNativePicker(ctx context.Context, fn func(extraOpts ...zenity.Option) (string, error)) (string, error) {
	EnableProcessHiDPI()

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	if prevDPI := applyPerMonitorDPI(procSetThreadDpiAwarenessContext); prevDPI != 0 {
		defer procSetThreadDpiAwarenessContext.Call(prevDPI)
	}

	comErr := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED|windows.COINIT_DISABLE_OLE1DDE)
	if comErr == nil || comErr == syscall.Errno(windows.S_FALSE) {
		defer windows.CoUninitialize()
	}

	var extraOpts []zenity.Option
	if owner := createHiddenOwnerWindow(); owner != 0 {
		defer destroyWindow(owner)
		extraOpts = append(extraOpts, zenity.Attach(uintptr(owner)))
	}

	if cleanupHook := installForegroundDialogHook(ctx); cleanupHook != nil {
		defer cleanupHook()
	}

	return fn(extraOpts...)
}

type foregroundHookState struct {
	ctx       context.Context
	dialog    windows.HWND
	activated bool
	promoteFn func(windows.HWND)
}

func (s *foregroundHookState) handleMessage(msg *cwpretStruct) {
	if msg.Wnd == 0 {
		return
	}
	switch msg.Message {
	case wmInitDialog:
		if s.dialog != 0 || isChildWindow(msg.Wnd) {
			return
		}
		s.dialog = msg.Wnd
		// Keep a taskbar button for the dialog even when owned by a hidden window.
		ensureAppWindowStyle(msg.Wnd)
	case wmWindowPosChanged:
		if s.activated || msg.Wnd != s.dialog {
			return
		}
		if s.ctx != nil && s.ctx.Err() != nil {
			return
		}
		if !windows.IsWindowVisible(msg.Wnd) {
			return
		}
		s.activated = true
		s.promoteFn(msg.Wnd)
	}
}

func installForegroundDialogHook(ctx context.Context) func() {
	tid := windows.GetCurrentThreadId()
	state := &foregroundHookState{
		ctx:       ctx,
		promoteFn: bringWindowToForeground,
	}

	foregroundHooksMu.Lock()
	foregroundHooks[tid] = state
	foregroundHooksMu.Unlock()

	hook, _, _ := procSetWindowsHookExW.Call(whCallWndProcRet, foregroundHookCB(), 0, uintptr(tid))
	if hook == 0 {
		foregroundHooksMu.Lock()
		delete(foregroundHooks, tid)
		foregroundHooksMu.Unlock()
		return nil
	}

	return func() {
		_, _, _ = procUnhookWindowsHookEx.Call(hook)
		foregroundHooksMu.Lock()
		delete(foregroundHooks, tid)
		foregroundHooksMu.Unlock()
	}
}

func foregroundHookProc(code, wParam uintptr, lParam *cwpretStruct) uintptr {
	if int32(code) >= 0 && lParam != nil &&
		(lParam.Message == wmInitDialog || lParam.Message == wmWindowPosChanged) {
		tid := windows.GetCurrentThreadId()
		foregroundHooksMu.Lock()
		state := foregroundHooks[tid]
		foregroundHooksMu.Unlock()
		if state != nil {
			state.handleMessage(lParam)
		}
	}
	r1, _, _ := procCallNextHookEx.Call(0, code, wParam, uintptr(unsafe.Pointer(lParam)))
	return r1
}

// createHiddenOwnerWindow creates an invisible, tool-window popup centered on
// the active foreground window so IFileOpenDialog opens on the active monitor
// and zenity skips enumerating/activating the backend console window.
func createHiddenOwnerWindow() windows.HWND {
	x, y := activeWindowCenter()
	r1, _, _ := procCreateWindowExW.Call(
		wsExToolWindow,
		uintptr(unsafe.Pointer(&staticClassName[0])),
		0,
		wsPopup,
		uintptr(x),
		uintptr(y),
		0,
		0,
		0,
		0,
		0,
		0,
	)
	return windows.HWND(r1)
}

func destroyWindow(hwnd windows.HWND) {
	_, _, _ = procDestroyWindow.Call(uintptr(hwnd))
}

func activeWindowCenter() (int32, int32) {
	fg := windows.GetForegroundWindow()
	if fg == 0 || isIconic(fg) {
		return 0, 0
	}
	var rc windows.Rect
	r1, _, _ := procGetWindowRect.Call(uintptr(fg), uintptr(unsafe.Pointer(&rc)))
	if r1 == 0 || rc.Right <= rc.Left || rc.Bottom <= rc.Top {
		return 0, 0
	}
	return (rc.Left + rc.Right) / 2, (rc.Top + rc.Bottom) / 2
}

// bringWindowToForeground promotes hwnd above other normal windows (such as an
// active browser) using a temporary TOPMOST bounce and foreground thread input
// attachment, then drops TOPMOST so the dialog behaves normally afterward.
func bringWindowToForeground(hwnd windows.HWND) {
	fg := windows.GetForegroundWindow()
	curTID := windows.GetCurrentThreadId()
	var fgTID uint32
	var attached bool
	if fg != 0 && fg != hwnd {
		fgTID, _ = windows.GetWindowThreadProcessId(fg, nil)
		if fgTID != 0 && fgTID != curTID {
			attached = attachThreadInput(curTID, fgTID, true)
		}
	}

	_, _, _ = procSetWindowPos.Call(uintptr(hwnd), hwndTopmost, 0, 0, 0, 0, swpNoMove|swpNoSize)
	_, _, _ = procSetWindowPos.Call(uintptr(hwnd), hwndNoTopmost, 0, 0, 0, 0, swpNoMove|swpNoSize)
	_, _, _ = procBringWindowToTop.Call(uintptr(hwnd))
	_, _, _ = procSetForegroundWindow.Call(uintptr(hwnd))
	_, _, _ = procSetActiveWindow.Call(uintptr(hwnd))

	if attached {
		attachThreadInput(curTID, fgTID, false)
	}
}

func isChildWindow(hwnd windows.HWND) bool {
	style, _, _ := procGetWindowLongW.Call(uintptr(hwnd), gwlStyle)
	return (uint32(style) & wsChild) != 0
}

func ensureAppWindowStyle(hwnd windows.HWND) {
	exStyle, _, _ := procGetWindowLongW.Call(uintptr(hwnd), gwlExStyle)
	updated := uint32(exStyle) | wsExAppWindow
	if updated != uint32(exStyle) {
		_, _, _ = procSetWindowLongW.Call(uintptr(hwnd), gwlExStyle, uintptr(updated))
	}
}

func isIconic(hwnd windows.HWND) bool {
	r1, _, _ := procIsIconic.Call(uintptr(hwnd))
	return r1 != 0
}

func attachThreadInput(attachTID, targetTID uint32, attach bool) bool {
	var flag uintptr
	if attach {
		flag = 1
	}
	r1, _, _ := procAttachThreadInput.Call(uintptr(attachTID), uintptr(targetTID), flag)
	return r1 != 0
}
