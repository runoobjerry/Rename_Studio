//go:build release

package webui

import (
	"embed"
	"io/fs"
)

// IsRelease reports whether the binary was built with embedded WebUI assets.
const IsRelease = true

//go:embed all:dist
var embedded embed.FS

// Embedded returns the prebuilt frontend/dist filesystem embedded into the
// release binary.
func Embedded() fs.FS {
	sub, err := fs.Sub(embedded, "dist")
	if err != nil {
		panic("webui: embedded dist subtree missing: " + err.Error())
	}
	return sub
}
