//go:build !release

package webui

import "io/fs"

// IsRelease reports whether the binary was built with embedded WebUI assets.
const IsRelease = false

// Embedded returns nil in development builds; static assets are omitted unless
// built with -tags release.
func Embedded() fs.FS {
	return nil
}
