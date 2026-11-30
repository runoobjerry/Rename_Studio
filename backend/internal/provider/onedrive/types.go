package onedrive

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/storage"
)

func isJSONObject(raw []byte) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) > 0 && trimmed[0] == '{'
}

type graphParentRef struct {
	ID      string  `json:"id"`
	Path    string  `json:"path"`
	DriveID *string `json:"driveId"`
}

type optionalInt64 struct {
	Value *int64
}

func (o *optionalInt64) UnmarshalJSON(data []byte) error {
	o.Value = nil
	if n, err := strconv.ParseInt(string(bytes.TrimSpace(data)), 10, 64); err == nil {
		o.Value = &n
	}
	return nil
}

type graphItem struct {
	ID                   string          `json:"id"`
	Name                 *string         `json:"name"`
	ParentReference      *graphParentRef `json:"parentReference"`
	RemoteItem           *graphItem      `json:"remoteItem"`
	Folder               json.RawMessage `json:"folder"`
	Root                 json.RawMessage `json:"root"`
	Size                 optionalInt64   `json:"size"`
	LastModifiedDateTime *string         `json:"lastModifiedDateTime"`
}

type graphListPage struct {
	Value    []*graphItem    `json:"value"`
	NextLink json.RawMessage `json:"@odata.nextLink"`
}

func parseNextLink(raw json.RawMessage) (string, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return "", nil
	}
	var next string
	if err := json.Unmarshal(trimmed, &next); err != nil || next == "" {
		return "", storage.NewDirectoryMetadataConflict("Microsoft Graph returned an invalid pagination link")
	}
	return next, nil
}

func (g graphItem) toFileItem() (storage.FileItem, error) {
	if g.ID == "" || g.Name == nil {
		return storage.FileItem{}, storage.NewDirectoryMetadataConflict("Microsoft Graph returned incomplete file metadata")
	}

	var parent string
	var parentLoc *storage.Location
	if g.ParentReference != nil {
		if _, after, found := strings.Cut(g.ParentReference.Path, "root:"); found {
			parent = strings.Trim(after, "/")
		}
		if g.ParentReference.ID != "" {
			p := storage.IDLocation(g.ParentReference.ID)
			parentLoc = &p
		}
	}

	var modifiedAt *time.Time
	if g.LastModifiedDateTime != nil {
		if parsed, err := time.Parse(time.RFC3339Nano, *g.LastModifiedDateTime); err == nil {
			t := parsed.UTC()
			modifiedAt = &t
		}
	}

	isFolder := isJSONObject(g.Folder)
	var sizePtr *int64
	if !isFolder {
		sizePtr = g.Size.Value
	}

	loc := storage.IDLocation(g.ID)
	var canRename *bool
	if len(g.Root) > 0 {
		loc = storage.RootLocation()
		f := false
		canRename = &f
	}

	var resource, resourceParent storage.RenameResource
	identity := &g
	if g.RemoteItem != nil {
		identity = g.RemoteItem
	}
	if ref := identity.ParentReference; ref != nil && ref.DriveID != nil && *ref.DriveID != "" && identity.ID != "" {
		resource = storage.RenameResource{Drive: *ref.DriveID, ID: identity.ID}
		resourceParent = storage.RenameResource{Drive: *ref.DriveID, ID: ref.ID}
	}
	return storage.FileItem{
		RenameResource: resource,
		RenameParent:   resourceParent,
		ID:             g.ID,
		Name:           *g.Name,
		Path:           strings.Trim(parent+"/"+*g.Name, "/"),
		ParentPath:     parent,
		IsDirectory:    isFolder,
		Size:           sizePtr,
		ModifiedAt:     modifiedAt,
		Location:       &loc,
		ParentLocation: parentLoc,
		CanRename:      canRename,
	}, nil
}
