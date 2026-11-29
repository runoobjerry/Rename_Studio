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
	dpiAwarenessContextPerMonitorAware   = ^uintptr(3) + 1
	dpiAwarenessContextPerMonitorAwareV2 = ^uintptr(4) + 1

	winSFalse syscall.Errno = 1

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

	swpNoSize     = 0x0001
	swpNoMove     = 0x0002
	swpShowWindow = 0x0040
)

type cwpretStruct struct {
	Result  uintptr
	LParam  uintptr
	WParam  uintptr
	Message uint32
	Wnd     windows.HWND
}

type winRect struct {
	Left   int32
	Top    int32
	Right  int32
	Bottom int32
}

var (
	user32DPI = windows.NewLazySystemDLL("user32.dll")

	procSetProcessDpiAwarenessContext = user32DPI.NewProc("SetProcessDpiAwarenessContext")
	procSetThreadDpiAwarenessContext  = user32DPI.NewProc("SetThreadDpiAwarenessContext")
	procCreateWindowExW               = user32DPI.NewProc("CreateWindowExW")
	procDestroyWindow                 = user32DPI.NewProc("DestroyWindow")
	procSetWindowsHookExW             = user32DPI.NewProc("SetWindowsHookExW")
	procUnhookWindowsHookEx           = user32DPI.NewProc("UnhookWindowsHookEx")
	procCallNextHookEx                = user32DPI.NewProc("CallNextHookEx")
	procGetWindowLongW                = user32DPI.NewProc("GetWindowLongW")
	procSetWindowLongW                = user32DPI.NewProc("SetWindowLongW")
	procIsWindowVisible               = user32DPI.NewProc("IsWindowVisible")
	procIsIconic                      = user32DPI.NewProc("IsIconic")
	procGetWindowRect                 = user32DPI.NewProc("GetWindowRect")
	procGetForegroundWindow           = user32DPI.NewProc("GetForegroundWindow")
	procGetWindowThreadProcessId      = user32DPI.NewProc("GetWindowThreadProcessId")
	procAttachThreadInput             = user32DPI.NewProc("AttachThreadInput")
	procSetWindowPos                  = user32DPI.NewProc("SetWindowPos")
	procBringWindowToTop              = user32DPI.NewProc("BringWindowToTop")
	procSetForegroundWindow           = user32DPI.NewProc("SetForegroundWindow")
	procSetActiveWindow               = user32DPI.NewProc("SetActiveWindow")

	hiDPIOnce sync.Once

	foregroundHookOnce sync.Once
	foregroundHookCB   uintptr
	foregroundHooksMu  sync.Mutex
	foregroundHooks    = make(map[uint32]*foregroundHookState)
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
// Per-Monitor V2 DPI awareness, attaches a disposable hidden owner window so
// zenity does not flash the backend console, and promotes the displayed dialog
// above the active browser window.
func runWithNativePicker(ctx context.Context, fn func(extraOpts ...zenity.Option) (string, error)) (string, error) {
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

		var extraOpts []zenity.Option
		if owner := createHiddenOwnerWindow(); owner != 0 {
			defer destroyWindow(owner)
			extraOpts = append(extraOpts, zenity.Attach(uintptr(owner)))
		}

		if cleanupHook := installForegroundDialogHook(ctx); cleanupHook != nil {
			defer cleanupHook()
		}

		p, err := fn(extraOpts...)
		ch <- result{path: p, err: err}
	}()

	res := <-ch
	return res.path, res.err
}

type foregroundHookState struct {
	ctx       context.Context
	dialog    windows.HWND
	activated bool
	promoteFn func(windows.HWND)
}

func (s *foregroundHookState) handleMessage(msg *cwpretStruct) {
	if msg == nil || msg.Wnd == 0 {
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
		if !isWindowVisible(msg.Wnd) {
			return
		}
		s.activated = true
		promote := s.promoteFn
		if promote == nil {
			promote = bringWindowToForeground
		}
		promote(msg.Wnd)
	}
}

func installForegroundDialogHook(ctx context.Context) func() {
	if procSetWindowsHookExW.Find() != nil || procUnhookWindowsHookEx.Find() != nil || procCallNextHookEx.Find() != nil {
		return nil
	}
	foregroundHookOnce.Do(func() {
		foregroundHookCB = syscall.NewCallback(foregroundHookProc)
	})

	tid := windows.GetCurrentThreadId()
	state := &foregroundHookState{ctx: ctx}

	foregroundHooksMu.Lock()
	foregroundHooks[tid] = state
	foregroundHooksMu.Unlock()

	hook, _, _ := procSetWindowsHookExW.Call(whCallWndProcRet, foregroundHookCB, 0, uintptr(tid))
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
	if int32(code) >= 0 && lParam != nil {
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
	if procCreateWindowExW.Find() != nil || procDestroyWindow.Find() != nil {
		return 0
	}
	className, err := windows.UTF16PtrFromString("STATIC")
	if err != nil {
		return 0
	}
	emptyTitle, err := windows.UTF16PtrFromString("")
	if err != nil {
		return 0
	}
	x, y := activeWindowCenter()
	r1, _, _ := procCreateWindowExW.Call(
		wsExToolWindow,
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(emptyTitle)),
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
	if hwnd != 0 && procDestroyWindow.Find() == nil {
		_, _, _ = procDestroyWindow.Call(uintptr(hwnd))
	}
}

func activeWindowCenter() (int32, int32) {
	fg := getForegroundWindow()
	if fg == 0 || isIconic(fg) || procGetWindowRect.Find() != nil {
		return 0, 0
	}
	var rc winRect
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
	if hwnd == 0 {
		return
	}
	fg := getForegroundWindow()
	curTID := windows.GetCurrentThreadId()
	var fgTID uint32
	var attached bool
	if fg != 0 && fg != hwnd {
		fgTID = getWindowThreadProcessId(fg)
		if fgTID != 0 && fgTID != curTID {
			attached = attachThreadInput(curTID, fgTID, true)
		}
	}

	if procSetWindowPos.Find() == nil {
		_, _, _ = procSetWindowPos.Call(uintptr(hwnd), hwndTopmost, 0, 0, 0, 0, swpNoMove|swpNoSize|swpShowWindow)
		_, _, _ = procSetWindowPos.Call(uintptr(hwnd), hwndNoTopmost, 0, 0, 0, 0, swpNoMove|swpNoSize)
	}
	if procBringWindowToTop.Find() == nil {
		_, _, _ = procBringWindowToTop.Call(uintptr(hwnd))
	}
	if procSetForegroundWindow.Find() == nil {
		_, _, _ = procSetForegroundWindow.Call(uintptr(hwnd))
	}
	if procSetActiveWindow.Find() == nil {
		_, _, _ = procSetActiveWindow.Call(uintptr(hwnd))
	}

	if attached {
		attachThreadInput(curTID, fgTID, false)
	}
}

func isChildWindow(hwnd windows.HWND) bool {
	if procGetWindowLongW.Find() != nil {
		return false
	}
	style, _, _ := procGetWindowLongW.Call(uintptr(hwnd), gwlStyle)
	return (uint32(style) & wsChild) != 0
}

func ensureAppWindowStyle(hwnd windows.HWND) {
	if procGetWindowLongW.Find() != nil || procSetWindowLongW.Find() != nil {
		return
	}
	exStyle, _, _ := procGetWindowLongW.Call(uintptr(hwnd), gwlExStyle)
	updated := uint32(exStyle) | wsExAppWindow
	if updated != uint32(exStyle) {
		_, _, _ = procSetWindowLongW.Call(uintptr(hwnd), gwlExStyle, uintptr(updated))
	}
}

func isWindowVisible(hwnd windows.HWND) bool {
	if procIsWindowVisible.Find() != nil {
		return false
	}
	r1, _, _ := procIsWindowVisible.Call(uintptr(hwnd))
	return r1 != 0
}

func isIconic(hwnd windows.HWND) bool {
	if procIsIconic.Find() != nil {
		return false
	}
	r1, _, _ := procIsIconic.Call(uintptr(hwnd))
	return r1 != 0
}

func getForegroundWindow() windows.HWND {
	if procGetForegroundWindow.Find() != nil {
		return 0
	}
	r1, _, _ := procGetForegroundWindow.Call()
	return windows.HWND(r1)
}

func getWindowThreadProcessId(hwnd windows.HWND) uint32 {
	if procGetWindowThreadProcessId.Find() != nil {
		return 0
	}
	r1, _, _ := procGetWindowThreadProcessId.Call(uintptr(hwnd), 0)
	return uint32(r1)
}

func attachThreadInput(attachTID, targetTID uint32, attach bool) bool {
	if procAttachThreadInput.Find() != nil {
		return false
	}
	var flag uintptr
	if attach {
		flag = 1
	}
	r1, _, _ := procAttachThreadInput.Call(uintptr(attachTID), uintptr(targetTID), flag)
	return r1 != 0
}
