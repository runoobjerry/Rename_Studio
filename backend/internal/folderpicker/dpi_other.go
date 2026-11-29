//go:build !windows

package folderpicker

import (
	"context"

	"github.com/ncruces/zenity"
)

// EnableProcessHiDPI is a no-op outside Windows; macOS and Linux desktop tools handle DPI natively.
func EnableProcessHiDPI() {}

func runWithNativePicker(_ context.Context, fn func(extraOpts ...zenity.Option) (string, error)) (string, error) {
	return fn()
}
