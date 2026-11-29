package folderpicker

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/ncruces/zenity"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
)

// ChooseLocalDirectory opens the backend host's native directory chooser via ncruces/zenity.
func ChooseLocalDirectory(ctx context.Context, initialDir string) (string, bool, error) {
	if err := ctx.Err(); err != nil {
		return "", false, err
	}

	opts := []zenity.Option{
		zenity.Title(dialogTitle),
		zenity.Directory(),
		zenity.Context(ctx),
	}
	if initialDir != "" {
		cleanDir := filepath.Clean(initialDir)
		if info, err := os.Stat(cleanDir); err == nil && info.IsDir() {
			sep := string(filepath.Separator)
			if !strings.HasSuffix(cleanDir, sep) {
				cleanDir += sep
			}
			opts = append(opts, zenity.Filename(cleanDir))
		}
	}

	selected, err := runWithNativePicker(ctx, func(extraOpts ...zenity.Option) (string, error) {
		allOpts := make([]zenity.Option, 0, len(opts)+len(extraOpts))
		allOpts = append(allOpts, opts...)
		allOpts = append(allOpts, extraOpts...)
		return zenity.SelectFile(allOpts...)
	})
	if err != nil {
		if ctx.Err() != nil {
			return "", false, ctx.Err()
		}
		if errors.Is(err, zenity.ErrCanceled) {
			return "", false, nil
		}
		if errors.Is(err, zenity.ErrUnsupported) {
			return "", false, &fault.Error{
				Code:    fault.Provider,
				Message: "System folder picker is unavailable",
				Cause:   err,
			}
		}
		return "", false, &fault.Error{
			Code:    fault.Provider,
			Message: "System folder picker failed",
			Cause:   err,
		}
	}

	if selected == "" {
		return "", false, nil
	}
	resolved, err := resolvePickedPath(selected)
	if err != nil {
		return "", false, &fault.Error{
			Code:    fault.Provider,
			Message: "System folder picker failed",
			Cause:   err,
		}
	}
	return resolved, true, nil
}
