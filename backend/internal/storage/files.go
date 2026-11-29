package storage

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
)

// ErrDirectoryMetadataConflict marks a Provider fault caused by stale or
// conflicting cached directory metadata or ancestry.
var ErrDirectoryMetadataConflict = errors.New("directory metadata conflict")

// NewDirectoryMetadataConflict creates a PROVIDER_ERROR fault tagged with
// ErrDirectoryMetadataConflict so DirectoryService can invalidate stale cached
// ancestry and retry live.
func NewDirectoryMetadataConflict(message string) error {
	return &fault.Error{
		Code:    fault.Provider,
		Message: message,
		Cause:   ErrDirectoryMetadataConflict,
	}
}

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
		Size:           ClonePtr(f.Size),
		ModifiedAt:     ClonePtr(f.ModifiedAt),
		Location:       ClonePtr(f.Location),
		ParentLocation: ClonePtr(f.ParentLocation),
		CanRename:      ClonePtr(f.CanRename),
		MimeType:       ClonePtr(f.MimeType),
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

// Breadcrumbs appends the target folder breadcrumb to the parent breadcrumbs.
func (h DirectoryHint) Breadcrumbs(name string) []DirectoryBreadcrumb {
	out := make([]DirectoryBreadcrumb, len(h.ParentBreadcrumbs)+1)
	copy(out, h.ParentBreadcrumbs)
	out[len(h.ParentBreadcrumbs)] = DirectoryBreadcrumb{
		Name:     name,
		Location: IDLocation(h.Folder.ID),
	}
	return out
}

// DirectoryMetadata holds minimal provider directory identity for ancestry resolution.
type DirectoryMetadata struct {
	ID         string
	Name       string
	ParentID   *string
	ParentPath string
	DriveID    *string
}

// ResolveAncestry joins live parent IDs to a complete cached prefix when available.
// Metadata stays local to the current read and raises ErrDirectoryMetadataConflict on
// invalid, cross-drive, or cyclic ancestry.
func ResolveAncestry(
	ctx context.Context,
	directory DirectoryMetadata,
	root DirectoryMetadata,
	load func(ctx context.Context, id string) (DirectoryMetadata, error),
	lookup AncestorLookup,
) (DirectoryAncestry, error) {
	var suffix []DirectoryAncestryNode
	seen := make(map[string]struct{})
	current := directory
	for current.ID != root.ID {
		if current.ParentID == nil || *current.ParentID == "" {
			return DirectoryAncestry{}, NewDirectoryMetadataConflict("Provider returned invalid directory ancestry")
		}
		if current.DriveID != nil && !EqualPtr(current.DriveID, root.DriveID) {
			return DirectoryAncestry{}, NewDirectoryMetadataConflict("Provider returned ancestry from a different drive")
		}
		seen[current.ID] = struct{}{}
		suffix = append(suffix, DirectoryAncestryNode{ID: current.ID, Name: current.Name})
		parentID := *current.ParentID
		if _, dup := seen[parentID]; dup {
			return DirectoryAncestry{}, NewDirectoryMetadataConflict("Provider returned a cycle in directory ancestry")
		}
		if lookup != nil {
			prefix := lookup(parentID, false)
			if prefix != nil && len(prefix.Chain) > 0 &&
				prefix.Chain[0].ID == root.ID &&
				prefix.Chain[len(prefix.Chain)-1].ID == parentID &&
				EqualPtr(prefix.DriveID, root.DriveID) &&
				!ancestryOverlaps(prefix.Chain, seen) {
				chain := make([]DirectoryAncestryNode, 0, len(prefix.Chain)+len(suffix))
				chain = append(chain, prefix.Chain...)
				for i := len(suffix) - 1; i >= 0; i-- {
					chain = append(chain, suffix[i])
				}
				return DirectoryAncestry{
					Chain:   chain,
					DriveID: ClonePtr(root.DriveID),
				}, nil
			}
		}
		if parentID == root.ID {
			current = root
		} else {
			loaded, err := load(ctx, parentID)
			if err != nil {
				return DirectoryAncestry{}, err
			}
			current = loaded
		}
	}
	chain := make([]DirectoryAncestryNode, 0, 1+len(suffix))
	chain = append(chain, DirectoryAncestryNode{ID: root.ID, Name: root.Name})
	for i := len(suffix) - 1; i >= 0; i-- {
		chain = append(chain, suffix[i])
	}
	return DirectoryAncestry{
		Chain:   chain,
		DriveID: ClonePtr(root.DriveID),
	}, nil
}

func ancestryOverlaps(chain []DirectoryAncestryNode, seen map[string]struct{}) bool {
	for _, node := range chain {
		if _, ok := seen[node.ID]; ok {
			return true
		}
	}
	return false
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

// CloneRenameFile returns an independent deep copy of a RenameFile.
func CloneRenameFile(src RenameFile) RenameFile {
	return RenameFile{
		ID:             src.ID,
		Name:           src.Name,
		Path:           ClonePtr(src.Path),
		ParentPath:     ClonePtr(src.ParentPath),
		IsDirectory:    src.IsDirectory,
		Size:           ClonePtr(src.Size),
		ModifiedAt:     ClonePtr(src.ModifiedAt),
		Location:       ClonePtr(src.Location),
		ParentLocation: ClonePtr(src.ParentLocation),
		CanRename:      ClonePtr(src.CanRename),
		MimeType:       ClonePtr(src.MimeType),
	}
}

// CloneFileItem returns an independent deep copy of a FileItem.
func CloneFileItem(src FileItem) FileItem {
	return FileItem{
		ID:              src.ID,
		Name:            src.Name,
		Path:            src.Path,
		ParentPath:      src.ParentPath,
		IsDirectory:     src.IsDirectory,
		Size:            ClonePtr(src.Size),
		ModifiedAt:      ClonePtr(src.ModifiedAt),
		Location:        ClonePtr(src.Location),
		ParentLocation:  ClonePtr(src.ParentLocation),
		CanRename:       ClonePtr(src.CanRename),
		CanListChildren: ClonePtr(src.CanListChildren),
		MimeType:        ClonePtr(src.MimeType),
	}
}

// CloneDirectoryListing returns an independent deep copy of a DirectoryListing.
// Empty Items slices are normalized to non-nil so JSON always serializes [].
func CloneDirectoryListing(src DirectoryListing) DirectoryListing {
	items := make([]FileItem, len(src.Items))
	for i, item := range src.Items {
		items[i] = CloneFileItem(item)
	}
	return DirectoryListing{
		RootID:         src.RootID,
		Provider:       src.Provider,
		Path:           src.Path,
		ParentPath:     ClonePtr(src.ParentPath),
		Items:          items,
		StorageID:      ClonePtr(src.StorageID),
		Revision:       ClonePtr(src.Revision),
		Location:       ClonePtr(src.Location),
		ParentLocation: ClonePtr(src.ParentLocation),
		Breadcrumbs:    slices.Clone(src.Breadcrumbs),
		DirectoryID:    ClonePtr(src.DirectoryID),
		DriveID:        ClonePtr(src.DriveID),
	}
}

// ClonePtr returns a shallow copy of the value pointed to by v, or nil when v is nil.
func ClonePtr[T any](v *T) *T {
	if v == nil {
		return nil
	}
	c := *v
	return &c
}

// EqualPtr reports whether two optional pointers are both nil or point to equal values.
func EqualPtr[T comparable](a, b *T) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return *a == *b
}
