package tray

import (
	"fmt"
	"strings"
	"sync"
	"time"
)

const (
	// DefaultLeftClickDebounce suppresses duplicate WebUI launches when users
	// double-click the system tray icon out of habit.
	DefaultLeftClickDebounce = 400 * time.Millisecond

	primaryLangMask    = 0x03FF
	primaryLangChinese = 0x04
)

// Labels holds localized tray menu and startup error dialog text.
type Labels struct {
	OpenWebUI     string
	Quit          string
	ErrorTitle    string
	ErrorIntro    string
	ErrorGuidance string
	LogDirPrefix  string
}

// IsChinesePrimaryLangID reports whether a Win32 LANGID has LANG_CHINESE as its
// primary language identifier.
func IsChinesePrimaryLangID(langID uint16) bool {
	return (langID & primaryLangMask) == primaryLangChinese
}

// LabelsForChinese returns localized UI copy aligned with the macOS menu bar host.
func LabelsForChinese(isChinese bool) Labels {
	if isChinese {
		return Labels{
			OpenWebUI:     "打开 WebUI",
			Quit:          "退出",
			ErrorTitle:    "Rename Studio 启动失败",
			ErrorIntro:    "无法启动 Rename Studio：",
			ErrorGuidance: "请检查端口 8000 是否被其他程序占用，或确认配置文件有效后重试。",
			LogDirPrefix:  "日志目录：",
		}
	}
	return Labels{
		OpenWebUI:     "Open WebUI",
		Quit:          "Quit",
		ErrorTitle:    "Rename Studio Failed to Start",
		ErrorIntro:    "Unable to start Rename Studio:",
		ErrorGuidance: "Check whether port 8000 is in use by another program or verify your configuration, then try again.",
		LogDirPrefix:  "Log directory: ",
	}
}

// FormatStartupErrorMessage builds the native error dialog body with both the
// underlying error and concrete recovery guidance.
func FormatStartupErrorMessage(isChinese bool, err error, logDir string) string {
	labels := LabelsForChinese(isChinese)
	reason := ""
	if err != nil {
		reason = strings.TrimSpace(err.Error())
	}
	var b strings.Builder
	b.WriteString(labels.ErrorIntro)
	if reason != "" {
		b.WriteString("\n")
		b.WriteString(reason)
	}
	b.WriteString("\n\n")
	b.WriteString(labels.ErrorGuidance)
	if trimmedDir := strings.TrimSpace(logDir); trimmedDir != "" {
		fmt.Fprintf(&b, "\n%s%s", labels.LogDirPrefix, trimmedDir)
	}
	return b.String()
}

// ControllerOptions configures tray interaction callbacks and click debouncing.
type ControllerOptions struct {
	Debounce time.Duration
	Now      func() time.Time
	OnOpen   func()
	OnQuit   func()
}

// Controller coordinates tray click debouncing and idempotent shutdown transitions.
type Controller struct {
	mu            sync.Mutex
	debounce      time.Duration
	now           func() time.Time
	onOpen        func()
	onQuit        func()
	lastLeftClick time.Time
	hasLeftClick  bool
	shuttingDown  bool
}

// NewController constructs a tray interaction controller.
func NewController(opts ControllerOptions) *Controller {
	debounce := opts.Debounce
	if debounce <= 0 {
		debounce = DefaultLeftClickDebounce
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	return &Controller{
		debounce: debounce,
		now:      nowFn,
		onOpen:   opts.OnOpen,
		onQuit:   opts.OnQuit,
	}
}

// HandleLeftClick opens the WebUI on left-click while ignoring rapid repeat
// clicks within the debounce window and clicks during shutdown.
func (c *Controller) HandleLeftClick() bool {
	c.mu.Lock()
	if c.shuttingDown {
		c.mu.Unlock()
		return false
	}
	now := c.now()
	if c.hasLeftClick && now.Sub(c.lastLeftClick) < c.debounce {
		c.mu.Unlock()
		return false
	}
	c.lastLeftClick = now
	c.hasLeftClick = true
	onOpen := c.onOpen
	c.mu.Unlock()

	if onOpen != nil {
		onOpen()
	}
	return true
}

// HandleMenuOpen handles an explicit "Open WebUI" menu selection.
func (c *Controller) HandleMenuOpen() bool {
	c.mu.Lock()
	if c.shuttingDown {
		c.mu.Unlock()
		return false
	}
	onOpen := c.onOpen
	c.mu.Unlock()

	if onOpen != nil {
		onOpen()
	}
	return true
}

// HandleQuit initiates shutdown at most once and blocks further tray actions.
func (c *Controller) HandleQuit() bool {
	c.mu.Lock()
	if c.shuttingDown {
		c.mu.Unlock()
		return false
	}
	c.shuttingDown = true
	onQuit := c.onQuit
	c.mu.Unlock()

	if onQuit != nil {
		onQuit()
	}
	return true
}

// IsShuttingDown reports whether a quit transition has already started.
func (c *Controller) IsShuttingDown() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.shuttingDown
}
