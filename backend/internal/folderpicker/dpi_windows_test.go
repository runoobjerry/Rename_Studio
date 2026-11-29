//go:build windows

package folderpicker

import (
	"context"
	"runtime"
	"sync"
	"testing"

	"github.com/ncruces/zenity"
	"golang.org/x/sys/windows"
)

func TestEnableProcessHiDPIAndThreadContext(t *testing.T) {
	// Safe under concurrent calls.
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			EnableProcessHiDPI()
		}()
	}
	wg.Wait()

	getThreadCtx := user32DPI.NewProc("GetThreadDpiAwarenessContext")
	areEqual := user32DPI.NewProc("AreDpiAwarenessContextsEqual")
	if getThreadCtx.Find() != nil || areEqual.Find() != nil {
		return
	}

	gotPath, err := runWithNativePicker(context.Background(), func(extraOpts ...zenity.Option) (string, error) {
		if len(extraOpts) != 1 {
			t.Errorf("expected Attach option on Windows, got %d extra options", len(extraOpts))
		}

		cur, _, _ := getThreadCtx.Call()
		if cur == 0 {
			t.Error("expected non-zero thread DPI awareness context")
			return "", nil
		}
		v2, _, _ := areEqual.Call(cur, dpiAwarenessContextPerMonitorAwareV2)
		pm, _, _ := areEqual.Call(cur, dpiAwarenessContextPerMonitorAware)
		if v2 == 0 && pm == 0 {
			t.Errorf("expected Per-Monitor DPI awareness context inside native picker thread, got 0x%x", cur)
		}
		// Verify COM is already initialized in STA mode (MTA attempt must return RPC_E_CHANGED_MODE).
		comErr := windows.CoInitializeEx(0, windows.COINIT_MULTITHREADED|windows.COINIT_DISABLE_OLE1DDE)
		if comErr == nil {
			windows.CoUninitialize()
			t.Error("expected thread COM apartment to already be STA, got fresh MTA initialization")
		}
		return "ok", nil
	})
	if err != nil || gotPath != "ok" {
		t.Fatalf("runWithNativePicker returned (%q, %v)", gotPath, err)
	}

	foregroundHooksMu.Lock()
	remaining := len(foregroundHooks)
	foregroundHooksMu.Unlock()
	if remaining != 0 {
		t.Fatalf("expected foregroundHooks cleanup after picker exit, got %d entries", remaining)
	}
}

func TestForegroundHookStatePromotesVisibleTopLevelDialogOnce(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	owner := createHiddenOwnerWindow()
	if owner == 0 {
		t.Fatal("expected hidden owner window handle")
	}
	defer destroyWindow(owner)

	if isWindowVisible(owner) {
		t.Fatal("hidden owner window must not be visible")
	}

	promotions := 0
	var promotedHWND windows.HWND
	state := &foregroundHookState{
		ctx: context.Background(),
		promoteFn: func(h windows.HWND) {
			promotions++
			promotedHWND = h
		},
	}

	// Hidden window should not promote before becoming visible.
	state.handleMessage(&cwpretStruct{Message: wmInitDialog, Wnd: owner})
	if state.dialog != owner {
		t.Fatalf("expected dialog=%v, got %v", owner, state.dialog)
	}
	state.handleMessage(&cwpretStruct{Message: wmWindowPosChanged, Wnd: owner})
	if promotions != 0 {
		t.Fatalf("expected no promotion while dialog is hidden, got %d", promotions)
	}

	// Once visible, first WM_WINDOWPOSCHANGED promotes once and ignores subsequent events.
	const swShow = 5
	user32DPI.NewProc("ShowWindow").Call(uintptr(owner), swShow)
	state.handleMessage(&cwpretStruct{Message: wmWindowPosChanged, Wnd: owner})
	state.handleMessage(&cwpretStruct{Message: wmWindowPosChanged, Wnd: owner})
	if promotions != 1 || promotedHWND != owner {
		t.Fatalf("expected single promotion for %v, got count=%d hwnd=%v", owner, promotions, promotedHWND)
	}

	// Cancelled context must never trigger foreground promotion.
	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	cancelledPromotions := 0
	cancelledState := &foregroundHookState{
		ctx: cancelledCtx,
		promoteFn: func(windows.HWND) {
			cancelledPromotions++
		},
	}
	cancelledState.handleMessage(&cwpretStruct{Message: wmInitDialog, Wnd: owner})
	cancelledState.handleMessage(&cwpretStruct{Message: wmWindowPosChanged, Wnd: owner})
	if cancelledPromotions != 0 {
		t.Fatalf("expected cancelled context not to promote dialog, got %d", cancelledPromotions)
	}
}
