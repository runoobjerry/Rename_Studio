//go:build linux

package local

import (
	"bytes"
	"encoding/binary"
	"errors"
	"sync"
	"unsafe"

	"golang.org/x/sys/unix"
)

const linuxDirBufSize = 64 * 1024

var linuxDirBufPool = sync.Pool{
	New: func() any {
		buf := make([]byte, linuxDirBufSize)
		return &buf
	},
}

func listDirFromFD(dirFD int) ([]entryStat, error) {
	bufPtr := linuxDirBufPool.Get().(*[]byte)
	defer linuxDirBufPool.Put(bufPtr)
	buf := *bufPtr

	const reclenOff = int(unsafe.Offsetof(unix.Dirent{}.Reclen))
	const nameOff = int(unsafe.Offsetof(unix.Dirent{}.Name))

	entries := make([]entryStat, 0)

	for {
		n, err := unix.Getdents(dirFD, buf)
		if err != nil {
			if errors.Is(err, unix.EINTR) {
				continue
			}
			return nil, err
		}
		if n <= 0 {
			break
		}

		for pos := 0; pos < n; {
			if pos+reclenOff+2 > n {
				break
			}
			reclen := int(binary.NativeEndian.Uint16(buf[pos+reclenOff : pos+reclenOff+2]))
			if reclen <= nameOff || pos+reclen > n {
				break
			}
			rawName := buf[pos+nameOff : pos+reclen]
			pos += reclen

			if nul := bytes.IndexByte(rawName, 0); nul >= 0 {
				rawName = rawName[:nul]
			}
			if len(rawName) == 0 || string(rawName) == "." || string(rawName) == ".." {
				continue
			}
			name := string(rawName)

			var st unix.Stat_t
			if err := unix.Fstatat(dirFD, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
				if errors.Is(err, unix.ENOENT) {
					continue
				}
				return nil, err
			}
			entries = append(entries, unixStatToEntry(name, st))
		}
	}
	return entries, nil
}
