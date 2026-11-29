package storage

import (
	"context"
	"time"
)

// RenameFile is confirmed item metadata returned by single-item rename endpoints.
// Display paths may be nil when a cloud provider does not return them on direct rename.
type RenameFile struct {
	ID             string     `json:"id"`
	Name           string     `json:"name"`
	Path           *string    `json:"path"`
	ParentPath     *string    `json:"parent_path"`
	IsDirectory    bool       `json:"is_directory"`
	Size           *int64     `json:"size"`
	ModifiedAt     *time.Time `json:"modified_at"`
	Location       *Location  `json:"location"`
	ParentLocation *Location  `json:"parent_location"`
	CanRename      *bool      `json:"can_rename"`
	MimeType       *string    `json:"mime_type"`
}

// FileItem is a directory listing or batch execution item with non-null display paths.
type FileItem struct {
	ID              string     `json:"id"`
	Name            string     `json:"name"`
	Path            string     `json:"path"`
	ParentPath      string     `json:"parent_path"`
	IsDirectory     bool       `json:"is_directory"`
	Size            *int64     `json:"size"`
	ModifiedAt      *time.Time `json:"modified_at"`
	Location        *Location  `json:"location"`
	ParentLocation  *Location  `json:"parent_location"`
	CanRename       *bool      `json:"can_rename"`
	CanListChildren *bool      `json:"can_list_children"`
	MimeType        *string    `json:"mime_type"`
}

// ToRenameFile converts a FileItem into the single-rename metadata representation.
func (f FileItem) ToRenameFile() RenameFile {
	p := f.Path
	pp := f.ParentPath
	return RenameFile{
		ID:             f.ID,
		Name:           f.Name,
		Path:           &p,
		ParentPath:     &pp,
		IsDirectory:    f.IsDirectory,
		Size:           cloneInt64Ptr(f.Size),
		ModifiedAt:     cloneTimePtr(f.ModifiedAt),
		Location:       cloneLocationPtr(f.Location),
		ParentLocation: cloneLocationPtr(f.ParentLocation),
		CanRename:      cloneBoolPtr(f.CanRename),
		MimeType:       cloneStringPtr(f.MimeType),
	}
}

// ParentDirectory returns the item's canonical parent location.
func (f FileItem) ParentDirectory() Location {
	if f.ParentLocation != nil {
		return *f.ParentLocation
	}
	if f.ParentPath == "" {
		return RootLocation()
	}
	return PathLocation(f.ParentPath)
}

// DirectoryBreadcrumb represents one ancestor entry in a cloud directory path.
type DirectoryBreadcrumb struct {
	Name     string   `json:"name"`
	Location Location `json:"location"`
}

// DirectoryListing is the canonical response of a directory read.
type DirectoryListing struct {
	// RootID is internal root identity for cache ancestry; never serialized to HTTP.
	RootID         string                `json:"-"`
	Provider       string                `json:"provider"`
	Path           string                `json:"path"`
	ParentPath     *string               `json:"parent_path"`
	Items          []FileItem            `json:"items"`
	StorageID      *string               `json:"storage_id"`
	Revision       *int                  `json:"revision"`
	Location       *Location             `json:"location"`
	ParentLocation *Location             `json:"parent_location"`
	Breadcrumbs    []DirectoryBreadcrumb `json:"breadcrumbs"`
	DirectoryID    *string               `json:"directory_id"`
	DriveID        *string               `json:"drive_id"`
}

// DirectoryAncestryNode pairs an opaque provider directory ID with its display name.
type DirectoryAncestryNode struct {
	ID   string
	Name string
}

// DirectoryAncestry represents a cached root-to-directory chain.
type DirectoryAncestry struct {
	Chain     []DirectoryAncestryNode
	DriveID   *string
	ExpiresAt *time.Time
}

// Breadcrumbs converts the ancestry chain into API breadcrumbs with root as RootLocation.
func (a DirectoryAncestry) Breadcrumbs() []DirectoryBreadcrumb {
	out := make([]DirectoryBreadcrumb, len(a.Chain))
	for i, node := range a.Chain {
		loc := IDLocation(node.ID)
		if i == 0 {
			loc = RootLocation()
		}
		out[i] = DirectoryBreadcrumb{Name: node.Name, Location: loc}
	}
	return out
}

// AncestorLookup looks up a cached ancestry prefix by opaque ID or RootLocation.
// When key is nil, callers request the root prefix without knowing its opaque ID.
type AncestorLookup func(id string, isRoot bool) *DirectoryAncestry

// DirectoryHint carries cached parent context for normal cloud navigation.
type DirectoryHint struct {
	Folder            FileItem
	ParentID          string
	ParentLocation    Location
	ParentPath        string
	ParentBreadcrumbs []DirectoryBreadcrumb
	DriveID           *string
	RootID            *string
}

// DirectoryReadOptions configures how Driver.ReadDirectory uses hints and verification.
type DirectoryReadOptions struct {
	Hint           *DirectoryHint
	AncestorLookup AncestorLookup
	ReuseTarget    bool
	Verify         bool
}

// ExecutionLimits describes a provider's batch dispatch sizing.
type ExecutionLimits struct {
	BatchSize   int
	Concurrency int
}

// RenameRequest represents one item rename in a batch dispatch.
type RenameRequest struct {
	FileID  string
	NewName string
}

// RenameOutcome holds either the confirmed renamed FileItem or the failure error.
type RenameOutcome struct {
	File *FileItem
	Err  error
}

// Driver represents a storage driver bound to a specific connection revision.
type Driver interface {
	ProviderType() string
	ExecutionLimits() ExecutionLimits
	ReadDirectory(ctx context.Context, loc Location, opts DirectoryReadOptions) (DirectoryListing, error)
	ListDirectory(ctx context.Context, loc Location) (DirectoryListing, error)
	GetMetadata(ctx context.Context, fileID string) (FileItem, error)
	GetMetadataMany(ctx context.Context, fileIDs []string) ([]FileItem, error)
	GetSingleMetadata(ctx context.Context, fileID string) (RenameFile, error)
	Rename(ctx context.Context, fileID, newName string) (FileItem, error)
	RenameSingle(ctx context.Context, fileID, newName string) (RenameFile, error)
	RenameMany(ctx context.Context, reqs []RenameRequest) map[string]RenameOutcome
	ValidateName(name string) *NameValidationIssue
	ValidateTargetName(item FileItem, name string) *NameValidationIssue
	NormalizeName(name string) string
	Close() error
}

func cloneInt64Ptr(v *int64) *int64 {
	if v == nil {
		return nil
	}
	c := *v
	return &c
}

func cloneTimePtr(v *time.Time) *time.Time {
	if v == nil {
		return nil
	}
	c := *v
	return &c
}

func cloneLocationPtr(v *Location) *Location {
	if v == nil {
		return nil
	}
	c := *v
	return &c
}

func cloneBoolPtr(v *bool) *bool {
	if v == nil {
		return nil
	}
	c := *v
	return &c
}

func cloneStringPtr(v *string) *string {
	if v == nil {
		return nil
	}
	c := *v
	return &c
}
