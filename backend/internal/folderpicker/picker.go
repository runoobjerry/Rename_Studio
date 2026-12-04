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

// chooseLocalDirectory opens the backend host's native directory chooser via ncruces/zenity.
func chooseLocalDirectory(ctx context.Context, initialDir string) (string, bool, error) {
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
		return zenity.SelectFile(append(opts, extraOpts...)...)
	})
	if err != nil {
		switch {
		case ctx.Err() != nil:
			return "", false, ctx.Err()
		case errors.Is(err, zenity.ErrCanceled):
			return "", false, nil
		default:
			return "", false, &fault.Error{
				Code:    fault.Provider,
				Message: "System folder picker failed",
				Cause:   err,
			}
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

func resolvePickedPath(raw string) (string, error) {
	abs, err := filepath.Abs(raw)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return abs, nil
	}
	return resolved, nil
}
