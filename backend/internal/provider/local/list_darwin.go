//go:build darwin

package local

import (
	"bytes"
	"encoding/binary"
	"errors"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

const (
	darwinDirBufSize = 64 * 1024

	vnodeTypeReg = 1
	vnodeTypeDir = 2
	vnodeTypeLnk = 5
)

var darwinDirBufPool = sync.Pool{
	New: func() any {
		buf := make([]byte, darwinDirBufSize)
		return &buf
	},
}

var libc_getattrlistbulk_trampoline_addr uintptr

//go:cgo_import_dynamic libc_getattrlistbulk getattrlistbulk "/usr/lib/libSystem.B.dylib"

//go:linkname syscall_syscall6 syscall.syscall6
func syscall_syscall6(fn, a1, a2, a3, a4, a5, a6 uintptr) (r1, r2 uintptr, err syscall.Errno)

func getattrlistbulk(dirFD int, alist *unix.Attrlist, buf []byte, options uint64) (int, error) {
	r0, _, errno := syscall_syscall6(
		libc_getattrlistbulk_trampoline_addr,
		uintptr(dirFD),
		uintptr(unsafe.Pointer(alist)),
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(len(buf)),
		uintptr(options),
		0,
	)
	runtime.KeepAlive(alist)
	runtime.KeepAlive(buf)
	if errno != 0 {
		return 0, errno
	}
	return int(r0), nil
}

func listDirFromFD(dirFD int) ([]entryStat, error) {
	bufPtr := darwinDirBufPool.Get().(*[]byte)
	defer darwinDirBufPool.Put(bufPtr)
	buf := *bufPtr

	alist := &unix.Attrlist{
		Bitmapcount: unix.ATTR_BIT_MAP_COUNT,
		Commonattr: unix.ATTR_CMN_RETURNED_ATTRS |
			unix.ATTR_CMN_NAME |
			unix.ATTR_CMN_OBJTYPE |
			unix.ATTR_CMN_MODTIME |
			unix.ATTR_CMN_ERROR,
		Fileattr: unix.ATTR_FILE_DATALENGTH,
	}

	entries := make([]entryStat, 0)
	for {
		count, err := getattrlistbulk(dirFD, alist, buf, 0)
		if err != nil {
			if len(entries) == 0 && (errors.Is(err, unix.ENOTSUP) || errors.Is(err, unix.ENOSYS) || errors.Is(err, unix.EINVAL)) {
				return listDirViaReadDir(dirFD)
			}
			return nil, err
		}
		if count == 0 {
			break
		}

		parsed, ok, err := parseDarwinBulkBatch(dirFD, buf, count)
		if err != nil {
			return nil, err
		}
		if !ok {
			if len(entries) == 0 {
				return listDirViaReadDir(dirFD)
			}
			return nil, unix.EIO
		}
		entries = append(entries, parsed...)
	}
	return entries, nil
}

func parseDarwinBulkBatch(dirFD int, buf []byte, count int) ([]entryStat, bool, error) {
	out := make([]entryStat, 0, count)
	cursor := 0
	for range count {
		if cursor+4 > len(buf) {
			return nil, false, nil
		}
		recLen := int(binary.LittleEndian.Uint32(buf[cursor : cursor+4]))
		if recLen < 4 || cursor+recLen > len(buf) {
			return nil, false, nil
		}
		rec := buf[cursor : cursor+recLen]
		cursor += recLen

		if len(rec) < 24 {
			return nil, false, nil
		}
		// ATTR_CMN_RETURNED_ATTRS (attribute_set_t, 5 uint32s) is always packed immediately after length.
		retCommon := binary.LittleEndian.Uint32(rec[4:8])
		retFile := binary.LittleEndian.Uint32(rec[16:20])
		off := 24

		if retCommon&unix.ATTR_CMN_NAME == 0 || off+8 > len(rec) {
			return nil, false, nil
		}
		nameRel := int(int32(binary.LittleEndian.Uint32(rec[off : off+4])))
		nameLen := int(binary.LittleEndian.Uint32(rec[off+4 : off+8]))
		nameStart := off + nameRel
		nameEnd := nameStart + nameLen
		if nameStart < 0 || nameEnd < nameStart || nameEnd > len(rec) {
			return nil, false, nil
		}
		nameBytes := rec[nameStart:nameEnd]
		if nul := bytes.IndexByte(nameBytes, 0); nul >= 0 {
			nameBytes = nameBytes[:nul]
		}
		off += 8

		if len(nameBytes) == 0 || string(nameBytes) == "." || string(nameBytes) == ".." {
			continue
		}
		name := string(nameBytes)

		var objType uint32
		hasType := false
		if retCommon&unix.ATTR_CMN_OBJTYPE != 0 {
			if off+4 > len(rec) {
				return nil, false, nil
			}
			objType = binary.LittleEndian.Uint32(rec[off : off+4])
			hasType = true
			off += 4
		}

		var modTime time.Time
		hasModTime := false
		if retCommon&unix.ATTR_CMN_MODTIME != 0 {
			if off+16 > len(rec) {
				return nil, false, nil
			}
			sec := int64(binary.LittleEndian.Uint64(rec[off : off+8]))
			nsec := int64(binary.LittleEndian.Uint64(rec[off+8 : off+16]))
			modTime = time.Unix(sec, nsec).UTC()
			hasModTime = true
			off += 16
		}

		var entryErr uint32
		if retCommon&unix.ATTR_CMN_ERROR != 0 {
			if off+4 > len(rec) {
				return nil, false, nil
			}
			entryErr = binary.LittleEndian.Uint32(rec[off : off+4])
			off += 4
		}

		var size int64
		hasSize := false
		if retFile&unix.ATTR_FILE_DATALENGTH != 0 {
			if off+8 > len(rec) {
				return nil, false, nil
			}
			size = int64(binary.LittleEndian.Uint64(rec[off : off+8]))
			hasSize = true
		}

		isLink := hasType && objType == vnodeTypeLnk
		isDir := hasType && objType == vnodeTypeDir
		if entryErr == uint32(unix.ENOENT) {
			continue
		}
		// Symlinks, special files, or entries with per-entry errors fall back to lstat(dirFD, name)
		// to preserve exact size/mtime metadata parity without failing the batch.
		if entryErr != 0 || !hasType || !hasModTime || (!isDir && !hasSize) {
			var st unix.Stat_t
			if err := unix.Fstatat(dirFD, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
				if errors.Is(err, unix.ENOENT) {
					continue
				}
				return nil, true, err
			}
			out = append(out, unixStatToEntry(name, st))
			continue
		}

		out = append(out, entryStat{
			Name:    name,
			IsDir:   isDir,
			IsLink:  isLink,
			Size:    size,
			ModTime: modTime,
		})
	}
	return out, true, nil
}
