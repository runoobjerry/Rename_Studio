//go:build !windows

package logging

import "os"

func isLink(info os.FileInfo) bool { return info.Mode()&os.ModeSymlink != 0 }
