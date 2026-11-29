// Package local implements the local filesystem storage Provider.
package local

import (
	"cmp"
	"context"
	"errors"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/storage"
)

const (
	ProviderType          = "local"
	defaultBatchSize      = 20
	defaultBatchConcur    = 1
)

var _ storage.Driver = (*Driver)(nil)

type entryStat struct {
	Name    string
	IsDir   bool
	IsLink  bool
	Size    int64
	ModTime time.Time
}

// fsOps isolates platform filesystem operations so unit tests can inject
// deterministic OS errors and post-rename confirmation failures on any OS.
type fsOps interface {
	listDir(rootPath string, relParts []string) ([]entryStat, error)
	statEntry(rootPath string, relParts []string) (entryStat, error)
	renameEntry(
		rootPath string,
		parentParts []string,
		oldName, newName string,
		validateName func(string) *storage.NameValidationIssue,
	) (stat entryStat, committed bool, err error)
}

// Driver accesses a configured local directory subtree through the unified
// storage.Driver contract while enforcing root boundaries, symlink/junction
// rejection, and no-overwrite rename semantics.
type Driver struct {
	root string
	ops  fsOps
}

// NewDriver initializes a local storage driver rooted at rootPath.
// Missing root directories are created if possible, matching the Python baseline.
func NewDriver(rootPath string) (*Driver, error) {
	expanded, err := expandHome(rootPath)
	if err != nil {
		return nil, classifyOSError(err, nil)
	}
	abs, err := filepath.Abs(expanded)
	if err != nil {
		return nil, classifyOSError(err, nil)
	}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		return nil, classifyOSError(err, nil)
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, classifyOSError(err, nil)
	}
	return &Driver{
		root: resolved,
		ops:  osFSOps{},
	}, nil
}

// Root returns the canonical resolved absolute root directory path.
func (d *Driver) Root() string { return d.root }

func (d *Driver) ProviderType() string { return ProviderType }

func (d *Driver) ExecutionLimits() storage.ExecutionLimits {
	return storage.ExecutionLimits{
		BatchSize:   defaultBatchSize,
		Concurrency: defaultBatchConcur,
	}
}

func (d *Driver) Close() error { return nil }

func (d *Driver) ReadDirectory(ctx context.Context, loc storage.Location, _ storage.DirectoryReadOptions) (storage.DirectoryListing, error) {
	return d.ListDirectory(ctx, loc)
}

func (d *Driver) ListDirectory(ctx context.Context, loc storage.Location) (storage.DirectoryListing, error) {
	if err := ctx.Err(); err != nil {
		return storage.DirectoryListing{}, err
	}
	var relPath string
	switch loc.Kind {
	case storage.LocationRoot:
		if loc.Value != "" {
			return storage.DirectoryListing{}, &fault.Error{
				Code:    fault.Validation,
				Message: "Root location must not include a value",
			}
		}
		relPath = ""
	case storage.LocationPath, storage.LocationID:
		if loc.Kind == storage.LocationID && loc.Value == "" {
			return storage.DirectoryListing{}, &fault.Error{
				Code:    fault.Validation,
				Message: "Location ID must not be empty",
			}
		}
		normalized, err := storage.NormalizeStoragePath(loc.Value)
		if err != nil {
			return storage.DirectoryListing{}, err
		}
		relPath = normalized
	default:
		return storage.DirectoryListing{}, &fault.Error{
			Code:    fault.Validation,
			Message: "Unsupported storage location kind",
		}
	}

	items, err := d.ListFiles(ctx, relPath)
	if err != nil {
		return storage.DirectoryListing{}, err
	}

	canonical := storage.RootLocation()
	if relPath != "" {
		canonical = storage.PathLocation(relPath)
	}
	var parentPath *string
	var parentLoc *storage.Location
	if relPath != "" {
		parent := path.Dir(relPath)
		if parent == "." {
			parent = ""
		}
		parentPath = &parent
		pl := storage.RootLocation()
		if parent != "" {
			pl = storage.PathLocation(parent)
		}
		parentLoc = &pl
	}

	return storage.DirectoryListing{
		Provider:       ProviderType,
		Path:           relPath,
		ParentPath:     parentPath,
		Items:          items,
		Location:       &canonical,
		ParentLocation: parentLoc,
	}, nil
}

// ListFiles lists direct children of the relative directory path inside the configured root.
// Directories are ordered before files, then sorted by Unicode case-folded name.
func (d *Driver) ListFiles(ctx context.Context, relPath string) ([]storage.FileItem, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	parts, err := parseRelativePath(relPath)
	if err != nil {
		return nil, err
	}
	entries, err := d.ops.listDir(d.root, parts)
	if err != nil {
		return nil, d.mapError(err, map[string]any{"path": relPath})
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	parentRel := strings.Join(parts, "/")
	type sortableItem struct {
		item   storage.FileItem
		folded string
	}
	sortable := make([]sortableItem, len(entries))
	for i, entry := range entries {
		childRel := entry.Name
		if parentRel != "" {
			childRel = parentRel + "/" + entry.Name
		}
		sortable[i] = sortableItem{
			item:   toFileItem(childRel, parentRel, entry, false),
			folded: d.NormalizeName(entry.Name),
		}
	}

	slices.SortFunc(sortable, func(a, b sortableItem) int {
		if a.item.IsDirectory != b.item.IsDirectory {
			if a.item.IsDirectory {
				return -1
			}
			return 1
		}
		if c := cmp.Compare(a.folded, b.folded); c != 0 {
			return c
		}
		return cmp.Compare(a.item.Name, b.item.Name)
	})

	items := make([]storage.FileItem, len(sortable))
	for i, s := range sortable {
		items[i] = s.item
	}
	return items, nil
}

// GetMetadata reads metadata for a single non-link file or directory inside the configured root.
func (d *Driver) GetMetadata(ctx context.Context, fileID string) (storage.FileItem, error) {
	if err := ctx.Err(); err != nil {
		return storage.FileItem{}, err
	}
	parts, err := parseRelativePath(fileID)
	if err != nil {
		return storage.FileItem{}, err
	}
	entry, err := d.ops.statEntry(d.root, parts)
	if err != nil {
		return storage.FileItem{}, d.mapError(err, map[string]any{"file_id": fileID})
	}
	rel := strings.Join(parts, "/")
	parentRel := ""
	if len(parts) > 1 {
		parentRel = strings.Join(parts[:len(parts)-1], "/")
	}
	return toFileItem(rel, parentRel, entry, len(parts) == 0), nil
}

func (d *Driver) GetMetadataMany(ctx context.Context, fileIDs []string) ([]storage.FileItem, error) {
	items := make([]storage.FileItem, 0, len(fileIDs))
	for _, id := range fileIDs {
		item, err := d.GetMetadata(ctx, id)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, nil
}

func (d *Driver) GetSingleMetadata(ctx context.Context, fileID string) (storage.RenameFile, error) {
	item, err := d.GetMetadata(ctx, fileID)
	if err != nil {
		return storage.RenameFile{}, err
	}
	return item.ToRenameFile(), nil
}

// Rename renames a file or directory within its current parent directory without
// overwriting existing entries or following symlinks/junctions.
func (d *Driver) Rename(ctx context.Context, fileID, newName string) (storage.FileItem, error) {
	if err := ctx.Err(); err != nil {
		return storage.FileItem{}, err
	}
	parts, err := parseRelativePath(fileID)
	if err != nil {
		return storage.FileItem{}, err
	}
	if len(parts) == 0 {
		return storage.FileItem{}, &fault.Error{
			Code:    fault.Validation,
			Message: "Configured storage root cannot be renamed",
			Details: map[string]any{"reason": "ROOT_RENAME_UNSUPPORTED", "params": map[string]any{}},
		}
	}

	parentParts := parts[:len(parts)-1]
	oldName := parts[len(parts)-1]
	entry, committed, err := d.ops.renameEntry(d.root, parentParts, oldName, newName, d.ValidateName)
	if err != nil {
		if committed {
			osErr := classifyOSError(err, nil)
			return storage.FileItem{}, &fault.Error{
				Code:    fault.RenameOutcomeUnknown,
				Message: "Local rename completed but confirmation metadata could not be read",
				Details: osErr.Details,
				Cause:   err,
			}
		}
		return storage.FileItem{}, d.mapError(err, map[string]any{
			"file_id":  fileID,
			"new_name": newName,
		})
	}

	parentRel := strings.Join(parentParts, "/")
	newRel := newName
	if parentRel != "" {
		newRel = parentRel + "/" + newName
	}
	entry.Name = newName
	return toFileItem(newRel, parentRel, entry, false), nil
}

func (d *Driver) RenameSingle(ctx context.Context, fileID, newName string) (storage.RenameFile, error) {
	item, err := d.Rename(ctx, fileID, newName)
	if err != nil {
		return storage.RenameFile{}, err
	}
	return item.ToRenameFile(), nil
}

func (d *Driver) RenameMany(ctx context.Context, reqs []storage.RenameRequest) map[string]storage.RenameOutcome {
	results := make(map[string]storage.RenameOutcome, len(reqs))
	for _, req := range reqs {
		item, err := d.Rename(ctx, req.FileID, req.NewName)
		if err != nil {
			results[req.FileID] = storage.RenameOutcome{Err: err}
			continue
		}
		itemCopy := item
		results[req.FileID] = storage.RenameOutcome{File: &itemCopy}
	}
	return results
}

func (d *Driver) ValidateName(name string) *storage.NameValidationIssue {
	return storage.ValidatePortableName(name)
}

func (d *Driver) ValidateTargetName(_ storage.FileItem, name string) *storage.NameValidationIssue {
	return d.ValidateName(name)
}

func (d *Driver) NormalizeName(name string) string {
	return storage.CaseFold(name)
}

func (d *Driver) mapError(err error, extra map[string]any) error {
	var fe *fault.Error
	if errors.As(err, &fe) {
		return fe
	}
	if errors.Is(err, errSymbolicLink) {
		return &fault.Error{
			Code:    fault.Validation,
			Message: "Symbolic links and directory junctions are not supported",
			Details: map[string]any{"reason": "SYMBOLIC_LINK_UNSUPPORTED", "params": map[string]any{}},
			Cause:   err,
		}
	}
	if errors.Is(err, errRenameConflict) {
		details := map[string]any{}
		if fileID, ok := extra["file_id"]; ok {
			details["file_id"] = fileID
		}
		if newName, ok := extra["new_name"]; ok {
			details["new_name"] = newName
		}
		return &fault.Error{
			Code:    fault.RenameConflict,
			Message: "Target filename already exists",
			Details: details,
			Cause:   err,
		}
	}
	var nameErr *nameValidationError
	if errors.As(err, &nameErr) {
		details := nameErr.issue.Details()
		details["new_name"] = nameErr.newName
		return &fault.Error{
			Code:    fault.Validation,
			Message: nameErr.issue.Message,
			Details: details,
		}
	}
	return classifyOSError(err, extra)
}

func toFileItem(rel, parentRel string, entry entryStat, isRoot bool) storage.FileItem {
	isDir := !entry.IsLink && entry.IsDir
	var sizePtr *int64
	if !isDir {
		sz := entry.Size
		sizePtr = &sz
	}
	var modPtr *time.Time
	if !entry.ModTime.IsZero() {
		mt := entry.ModTime.UTC()
		modPtr = &mt
	}
	loc := storage.RootLocation()
	if rel != "" {
		loc = storage.PathLocation(rel)
	}
	parentLoc := storage.RootLocation()
	if parentRel != "" {
		parentLoc = storage.PathLocation(parentRel)
	}
	canRename := !entry.IsLink && !isRoot

	return storage.FileItem{
		ID:             rel,
		Name:           entry.Name,
		Path:           rel,
		ParentPath:     parentRel,
		IsDirectory:    isDir,
		Size:           sizePtr,
		ModifiedAt:     modPtr,
		Location:       &loc,
		ParentLocation: &parentLoc,
		CanRename:      &canRename,
	}
}

// parseRelativePath validates and splits a root-relative path into clean segments.
// It rejects NUL bytes, Windows drive/UNC prefixes, and ".." traversal segments.
func parseRelativePath(raw string) ([]string, error) {
	if strings.ContainsRune(raw, 0) {
		return nil, &fault.Error{
			Code:    fault.Validation,
			Message: "Path contains a NUL character",
			Details: map[string]any{"reason": "NAME_NULL_CHARACTER", "params": map[string]any{}},
		}
	}
	if hasDriveOrVolumePrefix(raw) {
		return nil, outsideRootError()
	}
	normalized := strings.ReplaceAll(raw, "\\", "/")
	trimmed := strings.Trim(normalized, "/")
	if trimmed == "" {
		return nil, nil
	}
	rawParts := strings.Split(trimmed, "/")
	parts := make([]string, 0, len(rawParts))
	for _, seg := range rawParts {
		if seg == "" {
			continue
		}
		if seg == ".." {
			return nil, outsideRootError()
		}
		if seg == "." {
			return nil, &fault.Error{
				Code:    fault.Validation,
				Message: "Directory path cannot contain '.' or '..'",
			}
		}
		parts = append(parts, seg)
	}
	return parts, nil
}

func hasDriveOrVolumePrefix(raw string) bool {
	if filepath.VolumeName(raw) != "" {
		return true
	}
	// Reject Windows drive prefixes (e.g. "C:/foo" or "C:\foo") on all platforms
	// so path boundary tests behave consistently across Windows and macOS/Linux.
	if len(raw) >= 2 && raw[1] == ':' && ((raw[0] >= 'A' && raw[0] <= 'Z') || (raw[0] >= 'a' && raw[0] <= 'z')) {
		return true
	}
	if strings.HasPrefix(raw, `\\`) {
		return true
	}
	return false
}

func outsideRootError() error {
	return &fault.Error{
		Code:    fault.Validation,
		Message: "Path is outside the configured storage root",
		Details: map[string]any{"reason": "LOCATION_OUTSIDE_ROOT", "params": map[string]any{}},
	}
}

func expandHome(p string) (string, error) {
	if p == "~" || strings.HasPrefix(p, "~/") || (os.PathSeparator == '\\' && strings.HasPrefix(p, `~\`)) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(home, p[1:]), nil
	}
	return p, nil
}
