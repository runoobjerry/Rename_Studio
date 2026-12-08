// Package baidunetdisk implements the Baidu Netdisk storage provider.
package baidunetdisk

import (
	"cmp"
	"fmt"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/runoobjerry/Rename_Studio/backend/internal/fault"
	"github.com/runoobjerry/Rename_Studio/backend/internal/storage"
)

type errorEnvelope struct {
	Errno int                 `json:"errno"`
	Info  []fileManagerResult `json:"info"`
}

type listResponse struct {
	List []baiduFile `json:"list"`
}

type baiduFile struct {
	FSID           int64  `json:"fs_id"`
	Path           string `json:"path"`
	ServerFilename string `json:"server_filename"`
	IsDir          int    `json:"isdir"`
	Size           int64  `json:"size"`
	ServerMtime    int64  `json:"server_mtime"`
	LocalMtime     int64  `json:"local_mtime"`
}

type fileMetasResponse struct {
	List []baiduFileMeta `json:"list"`
}

type baiduFileMeta struct {
	FSID           int64  `json:"fs_id"`
	Path           string `json:"path"`
	Filename       string `json:"filename"`
	ServerFilename string `json:"server_filename"`
	IsDir          int    `json:"isdir"`
	Size           int64  `json:"size"`
	ServerMtime    int64  `json:"server_mtime"`
}

type fileManagerRenameEntry struct {
	Path    string `json:"path"`
	NewName string `json:"newname"`
}

type fileManagerResponse struct {
	TaskID int64 `json:"taskid"`
}

type fileManagerResult struct {
	Errno int `json:"errno"`
}

type uinfoResponse struct {
	Errno       int    `json:"errno"`
	UK          int64  `json:"uk"`
	BaiduName   string `json:"baidu_name"`
	NetdiskName string `json:"netdisk_name"`
}

func parseFSID(raw string) (int64, error) {
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 || strconv.FormatInt(id, 10) != raw {
		return 0, &fault.Error{
			Code:    fault.Validation,
			Message: "Invalid Baidu Netdisk file ID",
		}
	}
	return id, nil
}

// normalizeBaiduPath converts a Baidu absolute or root-relative path to a clean
// root-relative path without leading or trailing slashes.
func normalizeBaiduPath(raw string) (string, error) {
	if strings.ContainsRune(raw, 0) {
		return "", &fault.Error{
			Code:    fault.Validation,
			Message: "Path contains a NUL character",
			Details: map[string]any{"reason": "NAME_NULL_CHARACTER", "params": map[string]any{}},
		}
	}
	return storage.NormalizeStoragePath(raw)
}

func joinRelativePath(parentRel, name string) string {
	if parentRel == "" {
		return name
	}
	return parentRel + "/" + name
}

func splitParentRel(rel string) string {
	if parent := path.Dir(rel); parent != "." {
		return parent
	}
	return ""
}

func locationForRelPath(rel string) storage.Location {
	if rel == "" {
		return storage.RootLocation()
	}
	return storage.PathLocation(rel)
}

func toFileItem(
	fsID int64,
	name string,
	relPath string,
	isDir bool,
	size int64,
	mtime int64,
) storage.FileItem {
	id := strconv.FormatInt(fsID, 10)
	parentRel := splitParentRel(relPath)
	loc := locationForRelPath(relPath)
	parentLoc := locationForRelPath(parentRel)

	var sizePtr *int64
	if !isDir {
		sizePtr = new(size)
	}
	var modPtr *time.Time
	if mtime > 0 {
		modPtr = new(time.Unix(mtime, 0).UTC())
	}
	var canList *bool
	if isDir {
		canList = new(true)
	}

	return storage.FileItem{
		RenameResource:  storage.RenameResource{ID: id},
		RenameParent:    storage.RenameResource{ID: "/" + parentRel},
		ID:              id,
		Name:            name,
		Path:            relPath,
		ParentPath:      parentRel,
		IsDirectory:     isDir,
		Size:            sizePtr,
		ModifiedAt:      modPtr,
		Location:        &loc,
		ParentLocation:  &parentLoc,
		CanRename:       new(relPath != ""),
		CanListChildren: canList,
	}
}

func fileItemFromListEntry(entry baiduFile, expectedParentRel string) (storage.FileItem, error) {
	if entry.FSID <= 0 || entry.ServerFilename == "" {
		return storage.FileItem{}, storage.NewDirectoryMetadataConflict("Baidu Netdisk returned invalid directory entry")
	}
	rel, err := normalizeBaiduPath(entry.Path)
	if err != nil || rel == "" {
		return storage.FileItem{}, storage.NewDirectoryMetadataConflict("Baidu Netdisk returned invalid entry path")
	}
	if splitParentRel(rel) != expectedParentRel || path.Base(rel) != entry.ServerFilename {
		return storage.FileItem{}, storage.NewDirectoryMetadataConflict(
			fmt.Sprintf("Baidu Netdisk returned out-of-directory entry for %q", expectedParentRel),
		)
	}
	mtime := cmp.Or(entry.ServerMtime, entry.LocalMtime)
	return toFileItem(entry.FSID, entry.ServerFilename, rel, entry.IsDir == 1, entry.Size, mtime), nil
}

func fileItemFromMeta(meta baiduFileMeta) (storage.FileItem, error) {
	name := cmp.Or(meta.Filename, meta.ServerFilename)
	if meta.FSID <= 0 || name == "" {
		return storage.FileItem{}, &fault.Error{
			Code:    fault.Provider,
			Message: "Baidu Netdisk returned invalid item metadata",
			Details: map[string]any{"provider_type": ProviderType},
		}
	}
	rel, err := normalizeBaiduPath(meta.Path)
	if err != nil {
		return storage.FileItem{}, &fault.Error{
			Code:    fault.Provider,
			Message: "Baidu Netdisk returned invalid item metadata",
			Details: map[string]any{"provider_type": ProviderType},
			Cause:   err,
		}
	}
	return toFileItem(meta.FSID, name, rel, meta.IsDir == 1, meta.Size, meta.ServerMtime), nil
}
