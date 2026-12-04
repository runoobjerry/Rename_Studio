//go:build !windows

package tray

// Options configures the system tray icon and callbacks.
type Options struct {
	Tooltip string
	OnOpen  func()
	OnQuit  func()
}

// Handle represents a no-op tray handle on non-Windows platforms.
type Handle struct{}

// Start is a no-op on non-Windows platforms.
func Start(Options) (*Handle, error) {
	return nil, nil
}

// Close is a no-op on non-Windows platforms.
func (*Handle) Close() {}

// ShowStartupError is a no-op on non-Windows platforms.
func ShowStartupError(error, string) {}
