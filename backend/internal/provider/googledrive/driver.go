package googledrive

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/logging"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/provider/cloud"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/storage"
)

const (
	// DriveRoot is the default Google Drive v3 API base URL.
	DriveRoot = "https://www.googleapis.com/drive/v3"
	// FolderMIME identifies regular Google Drive folders.
	FolderMIME = "application/vnd.google-apps.folder"
	// ShortcutMIME identifies Google Drive shortcuts, which are not renamed by this app.
	ShortcutMIME = "application/vnd.google-apps.shortcut"
	// FileFields selects the exact Drive v3 file metadata fields required by Rename Studio.
	FileFields = "id,name,mimeType,parents,trashed,driveId,size,modifiedTime,capabilities(canRename,canListChildren)"

	// ReadConcurrency limits concurrent direct metadata reads in loadFiles.
	ReadConcurrency = 3
)

// ErrMissingAuth indicates a driver was constructed without an AuthService.
var ErrMissingAuth = errors.New("google drive driver requires an auth service")

// DriverOptions configures optional endpoints and collaborators for GoogleDriveDriver.
type DriverOptions struct {
	DriveRoot  string
	HTTPClient *http.Client
	Timeout    time.Duration
	Clock      cloud.Clock
	Logger     *logging.Logger
}

// Driver implements storage.Driver for Google Drive (My Drive).
type Driver struct {
	client    *Client
	driveRoot string
}

// NewDriver constructs a Google Drive storage driver.
func NewDriver(auth storage.AuthService, opts DriverOptions) *Driver {
	root := strings.TrimRight(opts.DriveRoot, "/")
	if root == "" {
		root = DriveRoot
	}
	parsedRoot, err := url.Parse(root)
	if err != nil || parsedRoot.Scheme == "" || parsedRoot.Host == "" {
		panic(fmt.Sprintf("googledrive: invalid DriveRoot %q", root))
	}
	return &Driver{
		client: NewClient(auth, ClientOptions{
			HTTPClient: opts.HTTPClient,
			Timeout:    opts.Timeout,
			Clock:      opts.Clock,
			Logger:     opts.Logger,
		}),
		driveRoot: root,
	}
}

func (d *Driver) ProviderType() string { return ProviderType }

// NormalizeName preserves exact casing because Google Drive names are case-sensitive.
func (d *Driver) NormalizeName(name string) string {
	return name
}

// ValidateName enforces Rename Studio's application policy for Google Drive titles.
func ValidateName(name string) *storage.NameValidationIssue {
	if strings.TrimSpace(name) == "" {
		return &storage.NameValidationIssue{
			Reason:  "NAME_EMPTY",
			Message: "Google Drive name cannot be empty",
		}
	}
	if strings.ContainsRune(name, '\x00') {
		return &storage.NameValidationIssue{
			Reason:  "NAME_NULL_CHARACTER",
			Message: "Google Drive name cannot contain a null character",
		}
	}
	return nil
}

// ValidateTargetName enforces My Drive root, shortcut, and title rules for a rename target.
func ValidateTargetName(item storage.FileItem, name string) *storage.NameValidationIssue {
	if item.Location != nil && item.Location.Kind == storage.LocationRoot {
		return &storage.NameValidationIssue{
			Reason:  "ROOT_RENAME_UNSUPPORTED",
			Message: "The My Drive root cannot be renamed",
		}
	}
	if item.MimeType != nil && *item.MimeType == ShortcutMIME {
		return &storage.NameValidationIssue{
			Reason:  "GOOGLE_DRIVE_SHORTCUT_RENAME_UNSUPPORTED",
			Message: "Google Drive shortcuts cannot be renamed by this application",
		}
	}
	return ValidateName(name)
}

func (d *Driver) ValidateTargetName(item storage.FileItem, name string) *storage.NameValidationIssue {
	return ValidateTargetName(item, name)
}

func (d *Driver) Close() error {
	return d.client.Close()
}

// ReadDirectory lists a My Drive folder using verify, parent-hint, cached-target,
// or live ancestry resolution modes.
func (d *Driver) ReadDirectory(
	ctx context.Context,
	loc storage.Location,
	opts storage.DirectoryReadOptions,
) (storage.DirectoryListing, error) {
	if loc.Kind == storage.LocationPath {
		return storage.DirectoryListing{}, &fault.Error{
			Code:    fault.Validation,
			Message: "Google Drive directories must be addressed by ID",
		}
	}
	if opts.Verify {
		return d.readDirectoryVerify(ctx, loc)
	}
	if opts.Hint != nil {
		return d.readDirectoryFromHint(ctx, opts.Hint)
	}
	if opts.ReuseTarget && opts.AncestorLookup != nil {
		lookupID := ""
		if loc.Kind == storage.LocationID {
			lookupID = loc.Value
		}
		if target := opts.AncestorLookup(lookupID, loc.Kind != storage.LocationID); target != nil && len(target.Chain) > 0 {
			return d.readDirectoryAncestry(ctx, *target, true)
		}
	}
	return d.readDirectoryLive(ctx, loc, opts.AncestorLookup)
}

func (d *Driver) readDirectoryVerify(ctx context.Context, loc storage.Location) (storage.DirectoryListing, error) {
	dirID := "root"
	if loc.Kind == storage.LocationID {
		dirID = loc.Value
	}
	items, err := d.listChildren(ctx, dirID, loc, nil, map[string]struct{}{dirID: {}})
	if err != nil {
		return storage.DirectoryListing{}, err
	}
	var actualID *string
	if loc.Kind == storage.LocationID {
		id := dirID
		actualID = &id
	} else if len(items) > 0 && items[0].ParentLocation != nil && items[0].ParentLocation.Kind == storage.LocationID {
		id := items[0].ParentLocation.Value
		actualID = &id
	}
	locCopy := loc
	return storage.DirectoryListing{
		Provider:    ProviderType,
		Location:    &locCopy,
		DirectoryID: actualID,
		Path:        "",
		ParentPath:  nil,
		Items:       items,
	}, nil
}

func (d *Driver) readDirectoryFromHint(
	ctx context.Context,
	hint *storage.DirectoryHint,
) (storage.DirectoryListing, error) {
	folder := hint.Folder
	if err := requireListingPermission(folder.CanListChildren); err != nil {
		return storage.DirectoryListing{}, err
	}
	name := folder.Name
	displayPath := joinDisplayPath(hint.ParentPath, name)
	loc := storage.IDLocation(folder.ID)
	ancestors := make(map[string]struct{}, len(hint.ParentBreadcrumbs)+2)
	for _, crumb := range hint.ParentBreadcrumbs {
		if crumb.Location.Kind == storage.LocationID {
			ancestors[crumb.Location.Value] = struct{}{}
		}
	}
	ancestors[hint.ParentID] = struct{}{}
	ancestors[folder.ID] = struct{}{}

	items, err := d.listChildren(ctx, folder.ID, loc, &displayPath, ancestors)
	if err != nil {
		return storage.DirectoryListing{}, err
	}
	// files.list may return an empty 200 response after folder access is revoked.
	if len(items) == 0 {
		dir, err := d.verifyEmptyFolder(ctx, folder.ID, []string{hint.ParentID}, nil, "Google Drive returned a different folder parent")
		if err != nil {
			return storage.DirectoryListing{}, err
		}
		name = *dir.Name
		displayPath = joinDisplayPath(hint.ParentPath, name)
	}

	parentPath := hint.ParentPath
	parentLoc := hint.ParentLocation
	var rootID string
	if hint.RootID != nil {
		rootID = *hint.RootID
	}
	return newDirectoryListing(
		rootID, folder.ID, displayPath, &parentPath,
		loc, &parentLoc, hint.Breadcrumbs(name), items,
	), nil
}

func (d *Driver) readDirectoryAncestry(
	ctx context.Context,
	ancestry storage.DirectoryAncestry,
	verifyEmpty bool,
) (storage.DirectoryListing, error) {
	chain := ancestry.Chain
	summary := cloud.SummarizeAncestry(chain, nil)
	displayPath := summary.DisplayPath

	items, err := d.listChildren(ctx, summary.DirID, summary.Canonical, &displayPath, summary.AncestorIDs)
	if err != nil {
		return storage.DirectoryListing{}, err
	}
	// Google may return an empty successful list after folder access is revoked.
	if verifyEmpty && len(items) == 0 {
		var expectedParents []string
		if len(chain) > 1 {
			expectedParents = []string{chain[len(chain)-2].ID}
		}
		expectedName := chain[len(chain)-1].Name
		if _, err := d.verifyEmptyFolder(ctx, summary.DirID, expectedParents, &expectedName, "Google Drive returned different folder ancestry"); err != nil {
			return storage.DirectoryListing{}, err
		}
	}
	return newDirectoryListing(
		summary.RootID, summary.DirID, displayPath, summary.ParentPath,
		summary.Canonical, summary.ParentLocation, ancestry.Breadcrumbs(), items,
	), nil
}

func (d *Driver) verifyEmptyFolder(
	ctx context.Context,
	dirID string,
	expectedParents []string,
	expectedName *string,
	conflictMsg string,
) (driveFile, error) {
	dir, err := d.getFile(ctx, dirID)
	if err != nil {
		return driveFile{}, err
	}
	if err := requireAvailable(dir); err != nil {
		return driveFile{}, err
	}
	if err := requireFolder(dir); err != nil {
		return driveFile{}, err
	}
	if !slices.Equal(dir.Parents, expectedParents) || (expectedName != nil && *dir.Name != *expectedName) {
		return driveFile{}, storage.NewDirectoryMetadataConflict(conflictMsg)
	}
	if err := requireListingPermission(dir.canListChildren()); err != nil {
		return driveFile{}, err
	}
	return dir, nil
}

func newDirectoryListing(
	rootID, dirID, displayPath string,
	parentPath *string,
	loc storage.Location,
	parentLoc *storage.Location,
	breadcrumbs []storage.DirectoryBreadcrumb,
	items []storage.FileItem,
) storage.DirectoryListing {
	return storage.DirectoryListing{
		RootID:         rootID,
		Provider:       ProviderType,
		Path:           displayPath,
		ParentPath:     parentPath,
		Location:       &loc,
		DirectoryID:    &dirID,
		ParentLocation: parentLoc,
		Breadcrumbs:    breadcrumbs,
		Items:          items,
	}
}

func (d *Driver) readDirectoryLive(
	ctx context.Context,
	loc storage.Location,
	lookup storage.AncestorLookup,
) (storage.DirectoryListing, error) {
	var knownRoot *storage.DirectoryAncestry
	if lookup != nil {
		knownRoot = lookup("", true)
	}

	var root storage.DirectoryMetadata
	var cache map[string]driveFile
	if knownRoot != nil && len(knownRoot.Chain) > 0 {
		root = storage.DirectoryMetadata{
			ID:   knownRoot.Chain[0].ID,
			Name: knownRoot.Chain[0].Name,
		}
		cache = make(map[string]driveFile)
	} else {
		rootFile, loadedCache, err := d.rootContext(ctx)
		if err != nil {
			return storage.DirectoryListing{}, err
		}
		root = storage.DirectoryMetadata{
			ID:   rootFile.ID,
			Name: *rootFile.Name,
		}
		cache = loadedCache
	}

	toMetadata := func(item driveFile) (storage.DirectoryMetadata, error) {
		if err := requireAvailable(item); err != nil {
			return storage.DirectoryMetadata{}, err
		}
		if err := requireFolder(item); err != nil {
			return storage.DirectoryMetadata{}, err
		}
		var parentIDPtr *string
		if item.ID != root.ID {
			pid, err := singleParentID(item)
			if err != nil {
				return storage.DirectoryMetadata{}, err
			}
			parentIDPtr = &pid
		}
		return storage.DirectoryMetadata{
			ID:       item.ID,
			Name:     *item.Name,
			ParentID: parentIDPtr,
		}, nil
	}

	dirID := root.ID
	if loc.Kind == storage.LocationID {
		dirID = loc.Value
	}
	dir := root
	if dirID != root.ID || knownRoot == nil {
		if err := d.loadFiles(ctx, []string{dirID}, cache); err != nil {
			return storage.DirectoryListing{}, err
		}
		dirFile := cache[dirID]
		meta, err := toMetadata(dirFile)
		if err != nil {
			return storage.DirectoryListing{}, err
		}
		if err := requireListingPermission(dirFile.canListChildren()); err != nil {
			return storage.DirectoryListing{}, err
		}
		dir = meta
	}

	ancestry, err := storage.ResolveAncestry(
		ctx,
		dir,
		root,
		func(ctx context.Context, folderID string) (storage.DirectoryMetadata, error) {
			if err := d.loadFiles(ctx, []string{folderID}, cache); err != nil {
				return storage.DirectoryMetadata{}, err
			}
			return toMetadata(cache[folderID])
		},
		lookup,
	)
	if err != nil {
		return storage.DirectoryListing{}, err
	}
	return d.readDirectoryAncestry(ctx, ancestry, false)
}

func (d *Driver) listChildren(
	ctx context.Context,
	directoryID string,
	loc storage.Location,
	displayPath *string,
	ancestorIDs map[string]struct{},
) ([]storage.FileItem, error) {
	items := make([]storage.FileItem, 0)
	seenIDs := make(map[string]struct{})
	seenTokens := make(map[string]struct{})

	resolvedParent := directoryID
	if displayPath == nil && loc.Kind == storage.LocationRoot {
		resolvedParent = ""
	}

	params := url.Values{
		"q":                         {fmt.Sprintf("'%s' in parents and trashed = false", escapeDriveQueryString(directoryID))},
		"spaces":                    {"drive"},
		"corpora":                   {"user"},
		"pageSize":                  {"1000"},
		"includeItemsFromAllDrives": {"false"},
		"supportsAllDrives":         {"false"},
		"fields":                    {fmt.Sprintf("kind,nextPageToken,incompleteSearch,files(%s)", FileFields)},
	}

	for {
		endpoint := d.driveRoot + "/files?" + params.Encode()
		resp, err := d.client.Do(ctx, cloud.Request{
			Method: http.MethodGet,
			URL:    endpoint,
		})
		if err != nil {
			return nil, err
		}

		page, err := parseFilePage(resp.Body)
		if err != nil {
			return nil, err
		}
		if page.IncompleteSearch {
			return nil, storage.NewDirectoryMetadataConflict("Google Drive returned an incomplete directory; refresh before continuing")
		}

		for _, item := range page.Files {
			if err := requireAvailable(*item); err != nil {
				return nil, err
			}
			if resolvedParent == "" {
				pid, err := singleParentID(*item)
				if err != nil {
					return nil, err
				}
				resolvedParent = pid
			}
			if !slices.Equal(item.Parents, []string{resolvedParent}) {
				return nil, storage.NewDirectoryMetadataConflict("Google Drive directory changed or contains invalid items; refresh it")
			}
			if _, dup := seenIDs[item.ID]; dup {
				return nil, storage.NewDirectoryMetadataConflict("Google Drive directory changed or contains invalid items; refresh it")
			}
			if _, inAncestors := ancestorIDs[item.ID]; inAncestors || item.ID == resolvedParent {
				return nil, storage.NewDirectoryMetadataConflict("Google Drive folder ancestry changed; refresh before continuing")
			}
			seenIDs[item.ID] = struct{}{}

			parentLoc := loc
			parentPath := ""
			if displayPath == nil {
				parentLoc = storage.IDLocation(resolvedParent)
			} else {
				parentPath = *displayPath
			}
			child := toFileItem(*item, storage.IDLocation(item.ID), &parentLoc, parentPath)
			if displayPath == nil {
				// Verification has no display path; never fabricate a relative path as current metadata.
				child.Path = ""
			}
			items = append(items, child)
		}

		if page.NextPageToken == nil {
			break
		}
		token := *page.NextPageToken
		if _, dup := seenTokens[token]; dup {
			return nil, storage.NewDirectoryMetadataConflict("Google Drive returned a repeated page token")
		}
		seenTokens[token] = struct{}{}
		// Tokens remain opaque query values; never follow them as URLs or stop at an empty page.
		params.Set("pageToken", token)
	}

	slices.SortStableFunc(items, func(a, b storage.FileItem) int {
		if a.IsDirectory != b.IsDirectory {
			if a.IsDirectory {
				return -1
			}
			return 1
		}
		if c := cmp.Compare(storage.CaseFold(a.Name), storage.CaseFold(b.Name)); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Name, b.Name); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
	return items, nil
}

// GetMetadata reads a single My Drive item's metadata with full ancestry resolution.
func (d *Driver) GetMetadata(ctx context.Context, fileID string) (storage.FileItem, error) {
	items, err := d.GetMetadataMany(ctx, []string{fileID})
	if err != nil {
		return storage.FileItem{}, err
	}
	return items[0], nil
}

// GetMetadataMany reads file metadata by ID and resolves shared ancestors while
// preserving requested order.
func (d *Driver) GetMetadataMany(ctx context.Context, fileIDs []string) ([]storage.FileItem, error) {
	if len(fileIDs) == 0 {
		return []storage.FileItem{}, nil
	}
	root, cache, sources, err := d.loadFilesWithAncestors(ctx, fileIDs)
	if err != nil {
		return nil, err
	}
	items := make([]storage.FileItem, len(sources))
	for i, src := range sources {
		chain, err := buildChain(src, root, cache)
		if err != nil {
			return nil, err
		}
		items[i] = fileItemFromChain(chain)
	}
	return items, nil
}

// GetSingleMetadata reads confirmed Drive v3 metadata for direct single-item verification
// without resolving ancestor display paths.
func (d *Driver) GetSingleMetadata(ctx context.Context, fileID string) (storage.RenameFile, error) {
	file, err := d.getFile(ctx, fileID)
	if err != nil {
		return storage.RenameFile{}, err
	}
	return toRenameFile(file), nil
}

type renamePayload struct {
	Name string `json:"name"`
}

// RenameSingle renames a Drive item by ID without fetching ancestry.
func (d *Driver) RenameSingle(ctx context.Context, fileID, newName string) (storage.RenameFile, error) {
	var item storage.RenameFile
	err := d.patchName(ctx, fileID, newName, func(current driveFile) error {
		item = toRenameFile(current)
		return nil
	})
	return item, err
}

// ResolveRenameParent resolves the path once for all files in the verified directory.
func (d *Driver) ResolveRenameParent(ctx context.Context, parent storage.Location, parentID string) (string, error) {
	if parent.Kind == storage.LocationRoot {
		return "", nil
	}
	item, err := d.GetMetadata(ctx, parentID)
	if err != nil {
		return "", err
	}
	if !item.IsDirectory || item.Path == "" {
		return "", storage.NewDirectoryMetadataConflict("Google Drive rename parent has no verified display path")
	}
	return item.Path, nil
}

// RenameItem uses parent metadata from the execution's live directory listing.
func (d *Driver) RenameItem(ctx context.Context, source storage.FileItem, newName string) (storage.FileItem, error) {
	var item storage.FileItem
	err := d.patchName(ctx, source.ID, newName, func(current driveFile) error {
		if !slices.Equal(current.Parents, []string{source.RenameParent.ID}) ||
			current.MIMEType != *source.MimeType || *current.Trashed || current.DriveID != nil {
			return &fault.Error{
				Code:    fault.RenameOutcomeUnknown,
				Message: "Google Drive item changed location or type during the write",
			}
		}
		parent := source.ParentDirectory()
		item = toFileItem(current, storage.IDLocation(current.ID), &parent, source.ParentPath)
		return nil
	})
	return item, err
}

func (d *Driver) patchName(ctx context.Context, fileID, newName string, accept func(driveFile) error) error {
	if issue := ValidateName(newName); issue != nil {
		return &fault.Error{Code: fault.Validation, Message: issue.Message, Details: issue.Details()}
	}
	body, err := json.Marshal(renamePayload{Name: newName})
	if err != nil {
		return err
	}
	_, err = d.client.Do(ctx, cloud.Request{
		Method: http.MethodPatch, URL: d.fileURL(fileID), Writing: true,
		Headers: map[string]string{"Content-Type": "application/json"}, Body: body,
		Accept: func(body []byte) error {
			current, parseErr := parseFile(body, fileID)
			if parseErr != nil {
				return &fault.Error{
					Code:    fault.RenameOutcomeUnknown,
					Message: "Google Drive returned invalid write metadata", Cause: parseErr,
				}
			}
			return accept(current)
		},
	})
	return err
}

func (d *Driver) loadFilesWithAncestors(ctx context.Context, fileIDs []string) (driveFile, map[string]driveFile, []driveFile, error) {
	root, cache, err := d.rootContext(ctx)
	if err != nil {
		return driveFile{}, nil, nil, err
	}
	if err := d.loadFiles(ctx, fileIDs, cache); err != nil {
		return driveFile{}, nil, nil, err
	}
	sources := make([]driveFile, len(fileIDs))
	for i, id := range fileIDs {
		sources[i] = cache[id]
	}
	if err := d.loadAncestors(ctx, sources, root, cache); err != nil {
		return driveFile{}, nil, nil, err
	}
	return root, cache, sources, nil
}

func (d *Driver) rootContext(ctx context.Context) (driveFile, map[string]driveFile, error) {
	root, err := d.getFile(ctx, "root")
	if err != nil {
		return driveFile{}, nil, err
	}
	if err := requireAvailable(root); err != nil {
		return driveFile{}, nil, err
	}
	if err := requireFolder(root); err != nil {
		return driveFile{}, nil, err
	}
	if len(root.Parents) > 0 {
		return driveFile{}, nil, storage.NewDirectoryMetadataConflict("Google Drive returned an invalid My Drive root")
	}
	cache := map[string]driveFile{
		"root":  root,
		root.ID: root,
	}
	return root, cache, nil
}

func (d *Driver) getFile(ctx context.Context, fileID string) (driveFile, error) {
	resp, err := d.client.Do(ctx, cloud.Request{
		Method: http.MethodGet,
		URL:    d.fileURL(fileID),
	})
	if err != nil {
		return driveFile{}, err
	}
	return parseFile(resp.Body, fileID)
}

func (d *Driver) loadFiles(ctx context.Context, fileIDs []string, cache map[string]driveFile) error {
	missing := uniqueMissingIDs(fileIDs, cache)
	loaded := make([]driveFile, len(missing))
	errs := make([]error, len(missing))
	var next atomic.Int64
	var wg sync.WaitGroup
	for range min(len(missing), ReadConcurrency) {
		wg.Go(func() {
			for ctx.Err() == nil {
				index := int(next.Add(1)) - 1
				if index >= len(missing) {
					return
				}
				loaded[index], errs[index] = d.getFile(ctx, missing[index])
			}
		})
	}
	wg.Wait()
	if int(next.Load()) < len(missing) {
		return ctx.Err()
	}
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	for i, id := range missing {
		cache[id] = loaded[i]
	}
	return nil
}

func (d *Driver) loadAncestors(
	ctx context.Context,
	items []driveFile,
	root driveFile,
	cache map[string]driveFile,
) error {
	pending := items
	visited := make(map[string]struct{})
	for len(pending) > 0 {
		var parents []string
		seenParent := make(map[string]struct{})
		for _, item := range pending {
			if err := requireAvailable(item); err != nil {
				return err
			}
			visited[item.ID] = struct{}{}
			if item.ID != root.ID {
				pid, err := singleParentID(item)
				if err != nil {
					return err
				}
				if _, dup := seenParent[pid]; !dup {
					seenParent[pid] = struct{}{}
					parents = append(parents, pid)
				}
			}
		}
		if err := d.loadFiles(ctx, parents, cache); err != nil {
			return err
		}
		var nextPending []driveFile
		for _, pid := range parents {
			parent := cache[pid]
			if err := requireFolder(parent); err != nil {
				return err
			}
			if _, done := visited[pid]; !done {
				nextPending = append(nextPending, parent)
			}
		}
		pending = nextPending
	}
	return nil
}

func (d *Driver) fileURL(fileID string) string {
	return d.driveRoot + "/files/" + cloud.PercentEncodeSegment(fileID) + "?" + fileQueryString()
}

func fileQueryString() string {
	return url.Values{
		"fields":            {FileFields},
		"supportsAllDrives": {"false"},
	}.Encode()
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

func uniqueMissingIDs(fileIDs []string, cache map[string]driveFile) []string {
	var missing []string
	seen := make(map[string]struct{}, len(fileIDs))
	for _, id := range fileIDs {
		if _, ok := cache[id]; ok {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		missing = append(missing, id)
	}
	return missing
}

func escapeDriveQueryString(value string) string {
	value = strings.ReplaceAll(value, `\`, `\\`)
	return strings.ReplaceAll(value, `'`, `\'`)
}

func joinDisplayPath(parentPath, name string) string {
	if parentPath == "" || name == "" {
		return parentPath + name
	}
	return parentPath + "/" + name
}

// compile-time interface assertion.
var _ storage.Driver = (*Driver)(nil)
