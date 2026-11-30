package googledrive

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/provider/cloud"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/storage"
)

type renamePayload struct {
	Name string `json:"name"`
}

type driveCapabilities struct {
	CanRename       *bool `json:"canRename"`
	CanListChildren *bool `json:"canListChildren"`
}

type driveSize struct {
	Value *int64
}

func (s *driveSize) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		s.Value = nil
		return nil
	}
	var raw string
	if trimmed[0] == '"' {
		if err := json.Unmarshal(trimmed, &raw); err != nil {
			return err
		}
	} else {
		raw = string(trimmed)
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n < 0 {
		return fmt.Errorf("invalid non-negative size %q", raw)
	}
	s.Value = &n
	return nil
}

type driveFile struct {
	ID           string             `json:"id"`
	Name         *string            `json:"name"`
	MIMEType     string             `json:"mimeType"`
	Parents      []string           `json:"parents"`
	Trashed      *bool              `json:"trashed"`
	DriveID      *string            `json:"driveId"`
	Size         driveSize          `json:"size"`
	ModifiedTime *time.Time         `json:"modifiedTime"`
	Capabilities *driveCapabilities `json:"capabilities"`
}

func (f driveFile) validate() error {
	if f.ID == "" || f.Name == nil || f.MIMEType == "" || f.Trashed == nil {
		return errors.New("missing required drive file fields")
	}
	return nil
}

func (f driveFile) canListChildren() *bool {
	if f.Capabilities == nil {
		return nil
	}
	return storage.ClonePtr(f.Capabilities.CanListChildren)
}

func (f driveFile) normalizeUTC() driveFile {
	if f.ModifiedTime != nil {
		utc := f.ModifiedTime.UTC()
		f.ModifiedTime = &utc
	}
	return f
}

func (f driveFile) baseAttrs() (isDir bool, size *int64, modifiedAt *time.Time, mimeType string, canRename *bool) {
	isDir = f.MIMEType == FolderMIME
	if !isDir {
		size = storage.ClonePtr(f.Size.Value)
	}
	if f.Capabilities != nil {
		canRename = storage.ClonePtr(f.Capabilities.CanRename)
	}
	return isDir, size, storage.ClonePtr(f.ModifiedTime), f.MIMEType, canRename
}

type driveFilePage struct {
	Kind             string       `json:"kind"`
	Files            []*driveFile `json:"files"`
	NextPageToken    *string      `json:"nextPageToken"`
	IncompleteSearch bool         `json:"incompleteSearch"`
}

func parseFile(body []byte, expectedID string) (driveFile, error) {
	var item driveFile
	if err := cloud.DecodeJSONObject(body, &item); err != nil || item.validate() != nil {
		return driveFile{}, storage.NewDirectoryMetadataConflict("Google Drive returned invalid file metadata")
	}
	if expectedID != "root" && item.ID != expectedID {
		return driveFile{}, storage.NewDirectoryMetadataConflict("Google Drive returned metadata for a different file")
	}
	return item.normalizeUTC(), nil
}

func parseFilePage(body []byte) (driveFilePage, error) {
	invalid := func() (driveFilePage, error) {
		return driveFilePage{}, storage.NewDirectoryMetadataConflict("Google Drive returned an invalid directory listing")
	}
	var page driveFilePage
	if err := cloud.DecodeJSONObject(body, &page); err != nil {
		return invalid()
	}
	if page.Kind != "drive#fileList" || (page.NextPageToken != nil && *page.NextPageToken == "") {
		return invalid()
	}
	for i, item := range page.Files {
		if item == nil || item.validate() != nil {
			return invalid()
		}
		normalized := item.normalizeUTC()
		page.Files[i] = &normalized
	}
	return page, nil
}

func buildChain(item driveFile, root driveFile, cache map[string]driveFile) ([]driveFile, error) {
	chain := []driveFile{item}
	seen := map[string]struct{}{item.ID: {}}
	for chain[len(chain)-1].ID != root.ID {
		pid, err := singleParentID(chain[len(chain)-1])
		if err != nil {
			return nil, err
		}
		parent, ok := cache[pid]
		if !ok {
			return nil, storage.NewDirectoryMetadataConflict("Google Drive folder ancestry changed; refresh before continuing")
		}
		if _, dup := seen[parent.ID]; dup {
			return nil, storage.NewDirectoryMetadataConflict("Google Drive folder ancestry changed; refresh before continuing")
		}
		seen[parent.ID] = struct{}{}
		chain = append(chain, parent)
	}
	slices.Reverse(chain)
	return chain, nil
}

func fileItemFromChain(chain []driveFile) storage.FileItem {
	rootID := chain[0].ID
	loc := func(id string) storage.Location {
		if id == rootID {
			return storage.RootLocation()
		}
		return storage.IDLocation(id)
	}
	item := chain[len(chain)-1]
	var parentLoc *storage.Location
	if len(chain) > 1 {
		p := loc(chain[len(chain)-2].ID)
		parentLoc = &p
	}
	parts := make([]string, max(0, len(chain)-2))
	for i := 1; i < len(chain)-1; i++ {
		parts[i-1] = *chain[i].Name
	}
	return toFileItem(item, loc(item.ID), parentLoc, strings.Join(parts, "/"))
}

func toFileItem(
	item driveFile,
	loc storage.Location,
	parent *storage.Location,
	parentPath string,
) storage.FileItem {
	isDir, size, modifiedAt, mimeType, canRename := item.baseAttrs()
	var path string
	if parent != nil {
		path = joinDisplayPath(parentPath, *item.Name)
	}
	if parent == nil || item.MIMEType == ShortcutMIME {
		f := false
		canRename = &f
	}
	var canList *bool
	if isDir {
		canList = item.canListChildren()
	}
	locCopy := loc
	var renameParent storage.RenameResource
	if len(item.Parents) == 1 {
		renameParent.ID = item.Parents[0]
	}
	return storage.FileItem{
		RenameResource:  storage.RenameResource{ID: item.ID},
		RenameParent:    renameParent,
		ID:              item.ID,
		Name:            *item.Name,
		Path:            path,
		ParentPath:      parentPath,
		IsDirectory:     isDir,
		Size:            size,
		ModifiedAt:      modifiedAt,
		Location:        &locCopy,
		ParentLocation:  storage.ClonePtr(parent),
		CanRename:       canRename,
		CanListChildren: canList,
		MimeType:        &mimeType,
	}
}

func toRenameFile(item driveFile) storage.RenameFile {
	// Identity and confirmed metadata do not require resolving ancestor display paths.
	isDir, size, modifiedAt, mimeType, canRename := item.baseAttrs()
	loc := storage.IDLocation(item.ID)
	var parentLoc *storage.Location
	if len(item.Parents) > 0 && item.Parents[0] != "" {
		p := storage.IDLocation(item.Parents[0])
		parentLoc = &p
	}
	return storage.RenameFile{
		ID:             item.ID,
		Name:           *item.Name,
		IsDirectory:    isDir,
		Size:           size,
		ModifiedAt:     modifiedAt,
		Location:       &loc,
		ParentLocation: parentLoc,
		CanRename:      canRename,
		MimeType:       &mimeType,
	}
}

func requireAvailable(item driveFile) error {
	if item.Trashed != nil && *item.Trashed {
		return &fault.Error{
			Code:    fault.NotFound,
			Message: "The Google Drive item is in the trash",
		}
	}
	if item.DriveID != nil {
		return &fault.Error{
			Code:    fault.Validation,
			Message: "Only My Drive items are supported",
		}
	}
	return nil
}

func requireFolder(item driveFile) error {
	if item.MIMEType != FolderMIME {
		return &fault.Error{
			Code:    fault.Validation,
			Message: "The Google Drive location is not a regular folder",
		}
	}
	return nil
}

func requireListingPermission(canList *bool) error {
	if canList != nil && !*canList {
		return &fault.Error{
			Code:    fault.PermissionDenied,
			Message: "Google Drive does not permit listing this folder",
		}
	}
	return nil
}

func singleParentID(item driveFile) (string, error) {
	if len(item.Parents) != 1 || item.Parents[0] == "" {
		return "", &fault.Error{
			Code:    fault.Validation,
			Message: "The item is outside My Drive",
		}
	}
	return item.Parents[0], nil
}

func joinDisplayPath(parentPath, name string) string {
	if parentPath == "" || name == "" {
		return parentPath + name
	}
	return parentPath + "/" + name
}
