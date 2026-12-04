//go:build windows

package tray

import (
	"cmp"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	trayIconID      = 1
	idiApplication  = 32512
	imageIcon       = 1
	lrDefaultColor  = 0x0000
	lrShared        = 0x8000
	smCXSmIcon      = 49
	smCYSmIcon      = 50
	defaultIconSize = 16

	nimAdd     = 0x00000000
	nimDelete  = 0x00000002
	nifMessage = 0x00000001
	nifIcon    = 0x00000002
	nifTip     = 0x00000004

	wmNull            = 0x0000
	wmDestroy         = 0x0002
	wmClose           = 0x0010
	wmQueryEndSession = 0x0011
	wmEndSession      = 0x0016
	wmSettingChange   = 0x001A
	wmContextMenu     = 0x007B

	uxthemeOrdinalSetPreferredAppMode = 135
	uxthemeOrdinalFlushMenuThemes     = 136
	preferredAppModeAllowDark         = 1
	win10DarkModeMinBuild             = 17763
	wmLButtonUp       = 0x0202
	wmRButtonUp       = 0x0205
	wmApp             = 0x8000
	wmTrayCallback    = wmApp + 1
	wmTrayStop        = wmApp + 2

	mfString    = 0x0000
	mfGrayed    = 0x0001
	mfDisabled  = 0x0002
	mfSeparator = 0x0800

	tpmLeftAlign   = 0x0000
	tpmRightButton = 0x0002
	tpmBottomAlign = 0x0020
	tpmNoNotify    = 0x0080
	tpmReturnCmd   = 0x0100

	mbOK            = 0x00000000
	mbIconError     = 0x00000010
	mbSetForeground = 0x00010000
	mbTopmost       = 0x00040000

	cmdOpenWebUI = 1001
	cmdQuit      = 1002
)

type wndClassExW struct {
	cbSize        uint32
	style         uint32
	lpfnWndProc   uintptr
	cbClsExtra    int32
	cbWndExtra    int32
	hInstance     windows.Handle
	hIcon         windows.Handle
	hCursor       windows.Handle
	hbrBackground windows.Handle
	lpszMenuName  *uint16
	lpszClassName *uint16
	hIconSm       windows.Handle
}

type winPoint struct {
	x int32
	y int32
}

type winMsg struct {
	hwnd    windows.HWND
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	pt      winPoint
}

type notifyIconDataW struct {
	cbSize           uint32
	hWnd             windows.HWND
	uID              uint32
	uFlags           uint32
	uCallbackMessage uint32
	hIcon            windows.Handle
	szTip            [128]uint16
	dwState          uint32
	dwStateMask      uint32
	szInfo           [256]uint16
	uVersion         uint32
	szInfoTitle      [64]uint16
	dwInfoFlags      uint32
	guidItem         windows.GUID
	hBalloonIcon     windows.Handle
}

var (
	kernel32Tray = windows.NewLazySystemDLL("kernel32.dll")
	user32Tray   = windows.NewLazySystemDLL("user32.dll")
	shell32Tray  = windows.NewLazySystemDLL("shell32.dll")
	uxthemeTray  = windows.NewLazySystemDLL("uxtheme.dll")

	procGetModuleHandleW         = kernel32Tray.NewProc("GetModuleHandleW")
	procGetUserDefaultUILanguage = kernel32Tray.NewProc("GetUserDefaultUILanguage")

	procRegisterClassExW       = user32Tray.NewProc("RegisterClassExW")
	procUnregisterClassW       = user32Tray.NewProc("UnregisterClassW")
	procCreateWindowExW        = user32Tray.NewProc("CreateWindowExW")
	procDestroyWindow          = user32Tray.NewProc("DestroyWindow")
	procDefWindowProcW         = user32Tray.NewProc("DefWindowProcW")
	procGetMessageW            = user32Tray.NewProc("GetMessageW")
	procTranslateMessage       = user32Tray.NewProc("TranslateMessage")
	procDispatchMessageW       = user32Tray.NewProc("DispatchMessageW")
	procPostMessageW           = user32Tray.NewProc("PostMessageW")
	procPostQuitMessage        = user32Tray.NewProc("PostQuitMessage")
	procRegisterWindowMessageW = user32Tray.NewProc("RegisterWindowMessageW")
	procLoadImageW             = user32Tray.NewProc("LoadImageW")
	procDestroyIcon            = user32Tray.NewProc("DestroyIcon")
	procGetSystemMetrics       = user32Tray.NewProc("GetSystemMetrics")
	procGetSystemMetricsForDpi = user32Tray.NewProc("GetSystemMetricsForDpi")
	procGetDpiForSystem        = user32Tray.NewProc("GetDpiForSystem")
	procCreatePopupMenu        = user32Tray.NewProc("CreatePopupMenu")
	procAppendMenuW            = user32Tray.NewProc("AppendMenuW")
	procDestroyMenu            = user32Tray.NewProc("DestroyMenu")
	procTrackPopupMenuEx       = user32Tray.NewProc("TrackPopupMenuEx")
	procSetForegroundWindow    = user32Tray.NewProc("SetForegroundWindow")
	procGetCursorPos           = user32Tray.NewProc("GetCursorPos")
	procMessageBoxW            = user32Tray.NewProc("MessageBoxW")

	procShellNotifyIconW = shell32Tray.NewProc("Shell_NotifyIconW")

	getTrayProcCB = sync.OnceValue(func() uintptr {
		return syscall.NewCallback(trayWndProc)
	})
	classSeq atomic.Uint64

	// initDarkModeMenus opts Win32 popup menus into Windows 10 (1809+) / 11 dark
	// mode via uxtheme.dll ordinals #135 (SetPreferredAppMode) and #136 (FlushMenuThemes),
	// returning the FlushMenuThemes procedure address when available.
	initDarkModeMenus = sync.OnceValue(func() uintptr {
		major, _, build := windows.RtlGetNtVersionNumbers()
		build &= 0xFFFF
		if major < 10 || (major == 10 && build < win10DarkModeMinBuild) {
			return 0
		}
		if err := uxthemeTray.Load(); err != nil {
			return 0
		}
		h := windows.Handle(uxthemeTray.Handle())
		if setMode, err := windows.GetProcAddressByOrdinal(h, uxthemeOrdinalSetPreferredAppMode); err == nil && setMode != 0 {
			_, _, _ = syscall.SyscallN(setMode, preferredAppModeAllowDark)
		}
		flush, err := windows.GetProcAddressByOrdinal(h, uxthemeOrdinalFlushMenuThemes)
		if err != nil || flush == 0 {
			return 0
		}
		_, _, _ = syscall.SyscallN(flush)
		return flush
	})

	instancesMu sync.RWMutex
	instances   = make(map[windows.HWND]*trayInstance)
)

// Options configures the Windows system tray icon and callbacks.
type Options struct {
	Tooltip string
	OnOpen  func()
	OnQuit  func()
}

// Handle represents a running Windows system tray message loop.
type Handle struct {
	hwnd      windows.HWND
	done      chan struct{}
	closeOnce sync.Once
}

type trayInstance struct {
	hwnd              windows.HWND
	hIcon             windows.Handle
	iconOwned         bool
	iconAdded         bool
	menuOpen          bool
	taskbarCreatedMsg uint32
	tooltip           string
	labels            Labels
	ctrl              *Controller
}

type trayStartResult struct {
	hwnd windows.HWND
	err  error
}

// Start launches the Windows system tray icon on a dedicated locked OS thread.
// In headless sessions without an Explorer shell (such as CI runners), Shell_NotifyIconW
// failure is non-fatal so the backend still runs and shuts down cleanly.
func Start(opts Options) (*Handle, error) {
	tooltip := cmp.Or(opts.Tooltip, "Rename Studio")

	ctrl := NewController(ControllerOptions{
		OnOpen: func() {
			if opts.OnOpen != nil {
				go opts.OnOpen()
			}
		},
		OnQuit: opts.OnQuit,
	})

	started := make(chan trayStartResult, 1)
	done := make(chan struct{})

	go runTrayLoop(tooltip, ctrl, started, done)

	res := <-started
	if res.err != nil {
		<-done
		return nil, res.err
	}
	return &Handle{
		hwnd: res.hwnd,
		done: done,
	}, nil
}

// Close removes the tray icon and stops the Win32 message loop.
func (h *Handle) Close() {
	if h == nil {
		return
	}
	h.closeOnce.Do(func() {
		if h.hwnd != 0 {
			_, _, _ = procPostMessageW.Call(uintptr(h.hwnd), wmTrayStop, 0, 0)
		}
		select {
		case <-h.done:
		case <-time.After(3 * time.Second):
		}
	})
}

// ShowStartupError displays a native Windows error dialog with the startup
// error and recovery guidance.
func ShowStartupError(err error, logDir string) {
	isChinese := IsChinesePrimaryLangID(getUserDefaultUILanguage())
	labels := LabelsForChinese(isChinese)
	body := FormatStartupErrorMessage(isChinese, err, logDir)

	titlePtr, titleErr := windows.UTF16PtrFromString(labels.ErrorTitle)
	bodyPtr, bodyErr := windows.UTF16PtrFromString(body)
	if titleErr != nil || bodyErr != nil {
		return
	}
	_, _, _ = procMessageBoxW.Call(
		0,
		uintptr(unsafe.Pointer(bodyPtr)),
		uintptr(unsafe.Pointer(titlePtr)),
		mbOK|mbIconError|mbSetForeground|mbTopmost,
	)
}

func runTrayLoop(tooltip string, ctrl *Controller, started chan<- trayStartResult, done chan<- struct{}) {
	defer close(done)

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	_ = initDarkModeMenus()

	hInst := getModuleHandle()
	className := fmt.Sprintf("RenameStudioTrayWindow_%d", classSeq.Add(1))
	classNamePtr, err := windows.UTF16PtrFromString(className)
	if err != nil {
		started <- trayStartResult{err: err}
		return
	}
	windowTitlePtr, err := windows.UTF16PtrFromString(tooltip)
	if err != nil {
		started <- trayStartResult{err: err}
		return
	}

	wc := wndClassExW{
		cbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
		lpfnWndProc:   getTrayProcCB(),
		hInstance:     hInst,
		lpszClassName: classNamePtr,
	}
	atom, _, regErr := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
	if atom == 0 {
		started <- trayStartResult{err: fmt.Errorf("register tray window class: %w", regErr)}
		return
	}
	defer func() {
		_, _, _ = procUnregisterClassW.Call(uintptr(unsafe.Pointer(classNamePtr)), uintptr(hInst))
	}()

	// Use a hidden top-level window (not HWND_MESSAGE) so broadcast messages
	// such as TaskbarCreated and WM_ENDSESSION are delivered.
	rawHWND, _, createErr := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(classNamePtr)),
		uintptr(unsafe.Pointer(windowTitlePtr)),
		0,
		0, 0, 0, 0,
		0,
		0,
		uintptr(hInst),
		0,
	)
	if rawHWND == 0 {
		started <- trayStartResult{err: fmt.Errorf("create tray message window: %w", createErr)}
		return
	}
	hwnd := windows.HWND(rawHWND)

	hIcon, iconOwned := loadTrayIcon(hInst)
	inst := &trayInstance{
		hwnd:              hwnd,
		hIcon:             hIcon,
		iconOwned:         iconOwned,
		taskbarCreatedMsg: registerTaskbarCreatedMessage(),
		tooltip:           tooltip,
		labels:            LabelsForChinese(IsChinesePrimaryLangID(getUserDefaultUILanguage())),
		ctrl:              ctrl,
	}

	instancesMu.Lock()
	instances[hwnd] = inst
	instancesMu.Unlock()

	defer func() {
		inst.removeIcon()
		if inst.iconOwned && inst.hIcon != 0 {
			_, _, _ = procDestroyIcon.Call(uintptr(inst.hIcon))
			inst.hIcon = 0
		}
		instancesMu.Lock()
		delete(instances, hwnd)
		instancesMu.Unlock()
	}()

	inst.addIcon()
	started <- trayStartResult{hwnd: hwnd}

	var msg winMsg
	for {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(ret) <= 0 {
			break
		}
		_, _, _ = procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		_, _, _ = procDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
	}
}

func trayWndProc(hwnd windows.HWND, msg uint32, wParam, lParam uintptr) uintptr {
	instancesMu.RLock()
	inst := instances[hwnd]
	instancesMu.RUnlock()

	if inst != nil {
		if inst.taskbarCreatedMsg != 0 && msg == inst.taskbarCreatedMsg {
			inst.iconAdded = false
			inst.addIcon()
			return 0
		}

		switch msg {
		case wmTrayCallback:
			switch uint32(lParam & 0xFFFF) {
			case wmLButtonUp:
				inst.ctrl.HandleLeftClick()
			case wmRButtonUp, wmContextMenu:
				inst.showContextMenu()
			}
			return 0
		case wmTrayStop:
			inst.removeIcon()
			_, _, _ = procDestroyWindow.Call(uintptr(hwnd))
			return 0
		case wmClose:
			inst.ctrl.HandleQuit()
			return 0
		case wmQueryEndSession:
			return 1
		case wmEndSession:
			if wParam != 0 {
				inst.ctrl.HandleQuit()
			}
			return 0
		case wmSettingChange:
			flushMenuThemes()
		case wmDestroy:
			inst.removeIcon()
			_, _, _ = procPostQuitMessage.Call(0)
			return 0
		}
	}

	r1, _, _ := procDefWindowProcW.Call(uintptr(hwnd), uintptr(msg), wParam, lParam)
	return r1
}

func (inst *trayInstance) addIcon() {
	var nid notifyIconDataW
	nid.cbSize = uint32(unsafe.Sizeof(nid))
	nid.hWnd = inst.hwnd
	nid.uID = trayIconID
	nid.uFlags = nifMessage | nifIcon | nifTip
	nid.uCallbackMessage = wmTrayCallback
	nid.hIcon = inst.hIcon
	copyUTF16(nid.szTip[:], inst.tooltip)

	r1, _, _ := procShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&nid)))
	if r1 != 0 {
		inst.iconAdded = true
	}
}

func (inst *trayInstance) removeIcon() {
	if !inst.iconAdded {
		return
	}
	var nid notifyIconDataW
	nid.cbSize = uint32(unsafe.Sizeof(nid))
	nid.hWnd = inst.hwnd
	nid.uID = trayIconID
	_, _, _ = procShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&nid)))
	inst.iconAdded = false
}

func (inst *trayInstance) showContextMenu() {
	if inst.menuOpen {
		return
	}
	inst.menuOpen = true
	defer func() { inst.menuOpen = false }()

	hMenu, _, _ := procCreatePopupMenu.Call()
	if hMenu == 0 {
		return
	}
	defer func() { _, _, _ = procDestroyMenu.Call(hMenu) }()

	itemFlags := uintptr(mfString)
	if inst.ctrl.IsShuttingDown() {
		itemFlags |= mfGrayed | mfDisabled
	}

	openTitle, err := windows.UTF16PtrFromString(inst.labels.OpenWebUI)
	if err != nil {
		return
	}
	quitTitle, err := windows.UTF16PtrFromString(inst.labels.Quit)
	if err != nil {
		return
	}

	_, _, _ = procAppendMenuW.Call(hMenu, itemFlags, cmdOpenWebUI, uintptr(unsafe.Pointer(openTitle)))
	_, _, _ = procAppendMenuW.Call(hMenu, mfSeparator, 0, 0)
	_, _, _ = procAppendMenuW.Call(hMenu, itemFlags, cmdQuit, uintptr(unsafe.Pointer(quitTitle)))

	var pt winPoint
	_, _, _ = procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	_, _, _ = procSetForegroundWindow.Call(uintptr(inst.hwnd))

	cmd, _, _ := procTrackPopupMenuEx.Call(
		hMenu,
		tpmReturnCmd|tpmNoNotify|tpmRightButton|tpmLeftAlign|tpmBottomAlign,
		uintptr(pt.x),
		uintptr(pt.y),
		uintptr(inst.hwnd),
		0,
	)
	_, _, _ = procPostMessageW.Call(uintptr(inst.hwnd), wmNull, 0, 0)

	switch cmd {
	case cmdOpenWebUI:
		inst.ctrl.HandleMenuOpen()
	case cmdQuit:
		inst.ctrl.HandleQuit()
	}
}

func getModuleHandle() windows.Handle {
	r1, _, _ := procGetModuleHandleW.Call(0)
	return windows.Handle(r1)
}

func getUserDefaultUILanguage() uint16 {
	if procGetUserDefaultUILanguage.Find() != nil {
		return 0
	}
	r1, _, _ := procGetUserDefaultUILanguage.Call()
	return uint16(r1)
}

func registerTaskbarCreatedMessage() uint32 {
	ptr, err := windows.UTF16PtrFromString("TaskbarCreated")
	if err != nil {
		return 0
	}
	r1, _, _ := procRegisterWindowMessageW.Call(uintptr(unsafe.Pointer(ptr)))
	return uint32(r1)
}

func smallIconSize() (int32, int32) {
	if procGetDpiForSystem.Find() == nil && procGetSystemMetricsForDpi.Find() == nil {
		dpi, _, _ := procGetDpiForSystem.Call()
		if dpi > 0 {
			cx, _, _ := procGetSystemMetricsForDpi.Call(smCXSmIcon, dpi)
			cy, _, _ := procGetSystemMetricsForDpi.Call(smCYSmIcon, dpi)
			if int32(cx) > 0 && int32(cy) > 0 {
				return int32(cx), int32(cy)
			}
		}
	}
	cx, _, _ := procGetSystemMetrics.Call(smCXSmIcon)
	cy, _, _ := procGetSystemMetrics.Call(smCYSmIcon)
	if int32(cx) > 0 && int32(cy) > 0 {
		return int32(cx), int32(cy)
	}
	return defaultIconSize, defaultIconSize
}

func loadTrayIcon(hInst windows.Handle) (windows.Handle, bool) {
	cx, cy := smallIconSize()
	if hInst != 0 {
		r1, _, _ := procLoadImageW.Call(
			uintptr(hInst),
			idiApplication,
			imageIcon,
			uintptr(cx),
			uintptr(cy),
			lrDefaultColor,
		)
		if r1 != 0 {
			return windows.Handle(r1), true
		}
	}
	r1, _, _ := procLoadImageW.Call(
		0,
		idiApplication,
		imageIcon,
		uintptr(cx),
		uintptr(cy),
		lrShared,
	)
	return windows.Handle(r1), false
}

func copyUTF16(dst []uint16, s string) {
	if len(dst) == 0 {
		return
	}
	encoded := utf16.Encode([]rune(s))
	limit := min(len(encoded), len(dst)-1)
	copy(dst[:limit], encoded[:limit])
	dst[limit] = 0
}

func flushMenuThemes() {
	if fn := initDarkModeMenus(); fn != 0 {
		_, _, _ = syscall.SyscallN(fn)
	}
}
