package tray

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestControllerLeftClickDebounce(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	opens := 0

	ctrl := NewController(ControllerOptions{
		Debounce: 400 * time.Millisecond,
		Now:      func() time.Time { return now },
		OnOpen:   func() { opens++ },
	})

	if !ctrl.HandleLeftClick() {
		t.Fatal("expected initial left click to open WebUI")
	}
	if opens != 1 {
		t.Fatalf("opens = %d, want 1", opens)
	}

	now = now.Add(150 * time.Millisecond)
	if ctrl.HandleLeftClick() {
		t.Fatal("expected rapid second click within debounce window to be ignored")
	}
	if opens != 1 {
		t.Fatalf("opens = %d, want 1 after debounced click", opens)
	}

	now = now.Add(250 * time.Millisecond)
	if !ctrl.HandleLeftClick() {
		t.Fatal("expected left click at debounce boundary to open WebUI")
	}
	if opens != 2 {
		t.Fatalf("opens = %d, want 2", opens)
	}
}

func TestControllerQuitIsIdempotentAndBlocksActions(t *testing.T) {
	opens := 0
	quits := 0

	ctrl := NewController(ControllerOptions{
		OnOpen: func() { opens++ },
		OnQuit: func() { quits++ },
	})

	if !ctrl.HandleMenuOpen() || opens != 1 {
		t.Fatalf("expected menu open before quit (opens=%d)", opens)
	}
	if !ctrl.HandleQuit() || quits != 1 || !ctrl.IsShuttingDown() {
		t.Fatalf("expected first quit to trigger shutdown (quits=%d, shuttingDown=%v)", quits, ctrl.IsShuttingDown())
	}

	if ctrl.HandleQuit() {
		t.Fatal("expected second quit to be ignored")
	}
	if ctrl.HandleLeftClick() {
		t.Fatal("expected left click during shutdown to be ignored")
	}
	if ctrl.HandleMenuOpen() {
		t.Fatal("expected menu open during shutdown to be ignored")
	}
	if opens != 1 || quits != 1 {
		t.Fatalf("unexpected callback counts after shutdown: opens=%d quits=%d", opens, quits)
	}
}

func TestLocalizationAndStartupErrorMessage(t *testing.T) {
	for _, langID := range []uint16{0x0804, 0x0404, 0x0C04} {
		if !IsChinesePrimaryLangID(langID) {
			t.Fatalf("expected langID 0x%04X to be detected as Chinese", langID)
		}
	}
	for _, langID := range []uint16{0x0409, 0x0411, 0x0000} {
		if IsChinesePrimaryLangID(langID) {
			t.Fatalf("expected langID 0x%04X not to be detected as Chinese", langID)
		}
	}

	zh := LabelsForChinese(true)
	if zh.OpenWebUI != "打开 WebUI" || zh.Quit != "退出" || zh.OpenLogDir != "打开日志目录" {
		t.Fatalf("unexpected Chinese labels: %+v", zh)
	}
	en := LabelsForChinese(false)
	if en.OpenWebUI != "Open WebUI" || en.Quit != "Quit" || en.OpenLogDir != "Open Log Folder" {
		t.Fatalf("unexpected English labels: %+v", en)
	}

	sampleErr := errors.New("listen 127.0.0.1:8000: bind failed")

	zhBody := FormatStartupErrorMessage(true, sampleErr)
	wantZh := zh.ErrorGuidance + "\n\n" + sampleErr.Error()
	if zhBody != wantZh {
		t.Fatalf("Chinese error message = %q, want %q", zhBody, wantZh)
	}

	enBody := FormatStartupErrorMessage(false, sampleErr)
	wantEn := en.ErrorGuidance + "\n\n" + sampleErr.Error()
	if enBody != wantEn {
		t.Fatalf("English error message = %q, want %q", enBody, wantEn)
	}

	if got := FormatStartupErrorMessage(true, nil); got != zh.ErrorGuidance {
		t.Fatalf("nil error message = %q, want %q", got, zh.ErrorGuidance)
	}
}

func TestExistingLogDir(t *testing.T) {
	dir := t.TempDir()
	if got := ExistingLogDir(" " + dir + " "); got != dir {
		t.Fatalf("ExistingLogDir(existing dir) = %q, want %q", got, dir)
	}

	filePath := filepath.Join(dir, "app.log")
	if err := os.WriteFile(filePath, []byte("log"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := ExistingLogDir(filePath); got != "" {
		t.Fatalf("ExistingLogDir(file) = %q, want empty", got)
	}
	if got := ExistingLogDir(filepath.Join(dir, "missing")); got != "" {
		t.Fatalf("ExistingLogDir(missing) = %q, want empty", got)
	}
	if got := ExistingLogDir("   "); got != "" {
		t.Fatalf("ExistingLogDir(blank) = %q, want empty", got)
	}
}
