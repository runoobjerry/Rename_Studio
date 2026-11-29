//go:build windows

package folderpicker

import (
	"context"
	"sync"
	"testing"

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

	gotPath, err := runWithNativePicker(context.Background(), func() (string, error) {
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
}
