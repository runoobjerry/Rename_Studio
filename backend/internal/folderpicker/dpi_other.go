//go:build !windows

package folderpicker

import "context"

// EnableProcessHiDPI is a no-op outside Windows; macOS and Linux desktop tools handle DPI natively.
func EnableProcessHiDPI() {}

func runWithNativePicker(_ context.Context, fn func() (string, error)) (string, error) {
	return fn()
}
