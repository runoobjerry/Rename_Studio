package onedrive

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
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
	// GraphRoot is the default Microsoft Graph v1.0 endpoint.
	GraphRoot = "https://graph.microsoft.com/v1.0"
	// ReadConcurrency limits concurrent direct metadata reads in GetMetadataMany.
	ReadConcurrency = 3
	// DriveItemSelect requests the exact fields required for OneDrive item mapping.
	DriveItemSelect = "id,name,parentReference,folder,root,size,lastModifiedDateTime,remoteItem"
)

// DriverOptions configures optional endpoints and collaborators for OneDriveDriver.
type DriverOptions struct {
	GraphRoot  string
	HTTPClient *http.Client
	Timeout    time.Duration
	Clock      cloud.Clock
	Logger     *logging.Logger
}

// Driver implements storage.Driver for Microsoft OneDrive personal accounts.
type Driver struct {
	client       *Client
	graphRoot    string
	graphScheme  string
	graphHost    string
	graphPathPre string
}

// NewDriver constructs an OneDrive storage driver.
func NewDriver(auth storage.AuthService, opts DriverOptions) *Driver {
	root := strings.TrimRight(opts.GraphRoot, "/")
	if root == "" {
		root = GraphRoot
	}
	parsed, err := url.Parse(root)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		panic(fmt.Sprintf("onedrive: invalid GraphRoot %q", root))
	}
	return &Driver{
		client: NewClient(auth, ClientOptions{
			HTTPClient: opts.HTTPClient,
			Timeout:    opts.Timeout,
			Clock:      opts.Clock,
			Logger:     opts.Logger,
		}),
		graphRoot:    root,
		graphScheme:  parsed.Scheme,
		graphHost:    parsed.Host,
		graphPathPre: strings.TrimRight(parsed.Path, "/") + "/",
	}
}

func (d *Driver) ProviderType() string { return ProviderType }

func (d *Driver) NormalizeName(name string) string {
	return storage.CaseFold(name)
}

func (d *Driver) ValidateTargetName(item storage.FileItem, name string) *storage.NameValidationIssue {
	return ValidateTargetName(item, name)
}

func (d *Driver) Close() error {
	return d.client.Close()
}

// ReadDirectory lists a OneDrive directory using verify, parent-hint, cached-target,
// or live ancestry resolution modes.
func (d *Driver) ReadDirectory(
	ctx context.Context,
	loc storage.Location,
	opts storage.DirectoryReadOptions,
) (storage.DirectoryListing, error) {
	if loc.Kind == storage.LocationPath {
		return storage.DirectoryListing{}, &fault.Error{
			Code:    fault.Validation,
			Message: "OneDrive directories must be addressed by ID",
		}
	}
	if opts.Verify {
		return d.readDirectoryVerify(ctx, loc)
	}
	if opts.Hint != nil {
		return d.readDirectoryFromHint(ctx, loc, opts.Hint)
	}
	if opts.ReuseTarget && opts.AncestorLookup != nil {
		var target *storage.DirectoryAncestry
		if loc.Kind == storage.LocationID {
			target = opts.AncestorLookup(loc.Value, false)
		} else {
			target = opts.AncestorLookup("", true)
		}
		if target != nil && len(target.Chain) > 0 {
			return d.readDirectoryFromTarget(ctx, target)
		}
	}
	return d.readDirectoryLive(ctx, loc, opts.AncestorLookup)
}

func (d *Driver) readDirectoryVerify(ctx context.Context, loc storage.Location) (storage.DirectoryListing, error) {
	var dirID string
	if loc.Kind == storage.LocationID {
		dirID = loc.Value
	}
	items, err := d.children(ctx, dirID)
	if err != nil {
		return storage.DirectoryListing{}, err
	}
	if dirID == "" && len(items) > 0 && items[0].ParentLocation != nil && items[0].ParentLocation.Kind == storage.LocationID {
		dirID = items[0].ParentLocation.Value
	}
	for i := range items {
		items[i].Path = ""
		items[i].ParentPath = ""
	}
	locCopy := loc
	var dirIDPtr *string
	if dirID != "" {
		dirIDPtr = &dirID
	}
	return storage.DirectoryListing{
		Provider:    ProviderType,
		Location:    &locCopy,
		DirectoryID: dirIDPtr,
		Items:       items,
	}, nil
}

func (d *Driver) readDirectoryFromHint(
	ctx context.Context,
	loc storage.Location,
	hint *storage.DirectoryHint,
) (storage.DirectoryListing, error) {
	folder := hint.Folder
	breadcrumbs := hint.Breadcrumbs(folder.Name)
	items, err := d.children(ctx, folder.ID)
	if err != nil {
		return storage.DirectoryListing{}, err
	}
	ancestors := make(map[string]struct{}, len(breadcrumbs)+1)
	for _, crumb := range breadcrumbs {
		if crumb.Location.Kind == storage.LocationID {
			ancestors[crumb.Location.Value] = struct{}{}
		}
	}
	ancestors[hint.ParentID] = struct{}{}
	if err := checkDirectoryItems(items, ancestors); err != nil {
		return storage.DirectoryListing{}, err
	}

	parentPath := folder.ParentPath
	if parentPath == "" && len(hint.ParentBreadcrumbs) > 1 {
		parts := make([]string, 0, len(hint.ParentBreadcrumbs)-1)
		for _, crumb := range hint.ParentBreadcrumbs[1:] {
			parts = append(parts, cloud.PercentEncodeSegment(crumb.Name))
		}
		parentPath = strings.Join(parts, "/")
	}
	displayPath := folder.Name
	if parentPath != "" {
		displayPath = parentPath + "/" + folder.Name
	}
	locCopy := loc
	dirID := folder.ID
	parentLoc := hint.ParentLocation
	var rootID string
	if hint.RootID != nil {
		rootID = *hint.RootID
	}
	return storage.DirectoryListing{
		RootID:         rootID,
		Provider:       ProviderType,
		Path:           displayPath,
		ParentPath:     &parentPath,
		Location:       &locCopy,
		DirectoryID:    &dirID,
		DriveID:        storage.ClonePtr(hint.DriveID),
		ParentLocation: &parentLoc,
		Items:          items,
		Breadcrumbs:    breadcrumbs,
	}, nil
}

func (d *Driver) readDirectoryFromTarget(
	ctx context.Context,
	target *storage.DirectoryAncestry,
) (storage.DirectoryListing, error) {
	summary := cloud.SummarizeAncestry(target.Chain, cloud.PercentEncodeSegment)
	items, err := d.children(ctx, summary.DirID)
	if err != nil {
		return storage.DirectoryListing{}, err
	}
	if err := checkDirectoryItems(items, summary.AncestorIDs); err != nil {
		return storage.DirectoryListing{}, err
	}

	dirID := summary.DirID
	canonical := summary.Canonical
	return storage.DirectoryListing{
		RootID:         summary.RootID,
		Provider:       ProviderType,
		Path:           summary.DisplayPath,
		ParentPath:     summary.ParentPath,
		Location:       &canonical,
		ParentLocation: summary.ParentLocation,
		DirectoryID:    &dirID,
		DriveID:        storage.ClonePtr(target.DriveID),
		Breadcrumbs:    target.Breadcrumbs(),
		Items:          items,
	}, nil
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
	var err error
	if knownRoot != nil && len(knownRoot.Chain) > 0 {
		root = storage.DirectoryMetadata{
			ID:      knownRoot.Chain[0].ID,
			Name:    knownRoot.Chain[0].Name,
			DriveID: storage.ClonePtr(knownRoot.DriveID),
		}
	} else {
		root, err = d.readRoot(ctx)
		if err != nil {
			return storage.DirectoryListing{}, err
		}
	}

	dir := root
	if loc.Kind == storage.LocationID && loc.Value != root.ID {
		dir, err = d.loadFolder(ctx, loc.Value, false)
		if err != nil {
			return storage.DirectoryListing{}, err
		}
	}

	ancestry, err := storage.ResolveAncestry(
		ctx,
		dir,
		root,
		func(ctx context.Context, folderID string) (storage.DirectoryMetadata, error) {
			return d.loadFolder(ctx, folderID, true)
		},
		lookup,
	)
	if err != nil {
		return storage.DirectoryListing{}, err
	}

	summary := cloud.SummarizeAncestry(ancestry.Chain, cloud.PercentEncodeSegment)
	var displayPath string
	var parentPathPtr *string
	if summary.ParentLocation != nil {
		displayParent := dir.ParentPath
		if displayParent == "" && summary.ParentPath != nil {
			displayParent = *summary.ParentPath
		}
		// Live Graph reads prefer Graph's parentReference.path and join the raw folder name.
		displayPath = strings.Trim(displayParent+"/"+dir.Name, "/")
		parentPathPtr = &displayParent
	}

	items, err := d.children(ctx, dir.ID)
	if err != nil {
		return storage.DirectoryListing{}, err
	}
	if err := checkDirectoryItems(items, summary.AncestorIDs); err != nil {
		return storage.DirectoryListing{}, err
	}

	dirID := dir.ID
	canonical := summary.Canonical
	return storage.DirectoryListing{
		RootID:         root.ID,
		Provider:       ProviderType,
		Path:           displayPath,
		ParentPath:     parentPathPtr,
		Location:       &canonical,
		DirectoryID:    &dirID,
		DriveID:        storage.ClonePtr(root.DriveID),
		ParentLocation: summary.ParentLocation,
		Items:          items,
		Breadcrumbs:    ancestry.Breadcrumbs(),
	}, nil
}

func (d *Driver) getGraphItem(ctx context.Context, endpoint string) (graphItem, error) {
	var raw graphItem
	if err := d.client.getJSON(ctx, endpoint, &raw); err != nil {
		if errors.Is(err, errInvalidGraphJSON) {
			return graphItem{}, storage.NewDirectoryMetadataConflict("Microsoft Graph returned incomplete file metadata")
		}
		return graphItem{}, err
	}
	return raw, nil
}

func (d *Driver) readRoot(ctx context.Context) (storage.DirectoryMetadata, error) {
	raw, err := d.getGraphItem(ctx, d.graphRoot+"/me/drive/root")
	if err != nil {
		return storage.DirectoryMetadata{}, err
	}
	item, err := raw.toFileItem()
	if err != nil {
		return storage.DirectoryMetadata{}, err
	}
	if !item.IsDirectory {
		return storage.DirectoryMetadata{}, &fault.Error{
			Code:    fault.Validation,
			Message: "Selected location is not a directory",
		}
	}
	var driveID *string
	if raw.ParentReference != nil && raw.ParentReference.DriveID != nil && *raw.ParentReference.DriveID != "" {
		driveID = storage.ClonePtr(raw.ParentReference.DriveID)
	}
	return storage.DirectoryMetadata{
		ID:      item.ID,
		Name:    item.Name,
		DriveID: driveID,
	}, nil
}

func (d *Driver) loadFolder(ctx context.Context, directoryID string, ancestor bool) (storage.DirectoryMetadata, error) {
	endpoint := d.graphRoot + "/me/drive/items/" + cloud.PercentEncodeSegment(directoryID)
	raw, err := d.getGraphItem(ctx, endpoint)
	if err != nil {
		return storage.DirectoryMetadata{}, err
	}
	item, err := raw.toFileItem()
	if err != nil {
		return storage.DirectoryMetadata{}, err
	}
	if item.ID != directoryID || item.Location.Kind == storage.LocationRoot {
		return storage.DirectoryMetadata{}, storage.NewDirectoryMetadataConflict("Microsoft Graph returned invalid directory identity")
	}
	if !item.IsDirectory {
		if ancestor {
			return storage.DirectoryMetadata{}, storage.NewDirectoryMetadataConflict("Microsoft Graph returned a non-directory ancestor")
		}
		return storage.DirectoryMetadata{}, &fault.Error{
			Code:    fault.Validation,
			Message: "Selected location is not a directory",
		}
	}
	if item.ParentLocation == nil || item.ParentLocation.Value == directoryID {
		return storage.DirectoryMetadata{}, storage.NewDirectoryMetadataConflict("Microsoft Graph returned an invalid parent directory ID")
	}
	if raw.ParentReference.DriveID != nil && *raw.ParentReference.DriveID == "" {
		return storage.DirectoryMetadata{}, storage.NewDirectoryMetadataConflict("Microsoft Graph returned an invalid drive ID")
	}
	parentID := item.ParentLocation.Value
	return storage.DirectoryMetadata{
		ID:         item.ID,
		Name:       item.Name,
		ParentID:   &parentID,
		ParentPath: item.ParentPath,
		DriveID:    storage.ClonePtr(raw.ParentReference.DriveID),
	}, nil
}

func (d *Driver) children(ctx context.Context, directoryID string) ([]storage.FileItem, error) {
	endpoint := "root"
	if directoryID != "" {
		endpoint = "items/" + cloud.PercentEncodeSegment(directoryID)
	}
	items, err := d.listURL(ctx, d.graphRoot+"/me/drive/"+endpoint+"/children")
	if err != nil {
		return nil, err
	}
	var parent *storage.Location
	if directoryID != "" {
		p := storage.IDLocation(directoryID)
		parent = &p
	}
	for i := range items {
		if parent == nil {
			if items[i].ParentLocation == nil {
				return nil, storage.NewDirectoryMetadataConflict("Microsoft Graph returned a missing root parent ID")
			}
			p := *items[i].ParentLocation
			parent = &p
		}
		if items[i].ID == parent.Value ||
			items[i].Location.Kind == storage.LocationRoot ||
			(items[i].ParentLocation != nil && *items[i].ParentLocation != *parent) {
			return nil, storage.NewDirectoryMetadataConflict("Microsoft Graph returned an item outside the requested directory")
		}
		p := *parent
		items[i].ParentLocation = &p
	}
	return items, nil
}

func checkDirectoryItems(items []storage.FileItem, ancestorIDs map[string]struct{}) error {
	for _, item := range items {
		if _, found := ancestorIDs[item.ID]; found {
			return storage.NewDirectoryMetadataConflict("Microsoft Graph returned inconsistent directory ancestry")
		}
	}
	return nil
}

func (d *Driver) listURL(ctx context.Context, baseURL string) ([]storage.FileItem, error) {
	currentURL := baseURL + "?$select=" + DriveItemSelect + "&$top=200"
	items := make([]storage.FileItem, 0)
	visited := make(map[string]struct{})
	seenIDs := make(map[string]struct{})
	page := 0

	for currentURL != "" {
		if !d.isValidPaginationURL(currentURL, visited) {
			return nil, storage.NewDirectoryMetadataConflict("Microsoft Graph returned an invalid pagination link")
		}
		visited[currentURL] = struct{}{}
		page++
		pageStarted := time.Now()

		var pageResp graphListPage
		if err := d.client.getJSON(ctx, currentURL, &pageResp); err != nil {
			if errors.Is(err, errInvalidGraphJSON) {
				return nil, storage.NewDirectoryMetadataConflict("Microsoft Graph returned an invalid directory listing")
			}
			return nil, err
		}
		if pageResp.Value == nil {
			return nil, storage.NewDirectoryMetadataConflict("Microsoft Graph returned an invalid directory listing")
		}
		for _, raw := range pageResp.Value {
			if raw == nil {
				return nil, storage.NewDirectoryMetadataConflict("Microsoft Graph returned an invalid directory item")
			}
			item, err := raw.toFileItem()
			if err != nil {
				return nil, err
			}
			if _, dup := seenIDs[item.ID]; dup {
				return nil, storage.NewDirectoryMetadataConflict("Microsoft Graph returned duplicate directory IDs; refresh the directory")
			}
			seenIDs[item.ID] = struct{}{}
			items = append(items, item)
		}
		d.client.Log(slog.LevelDebug, "Provider directory page received page=%d item_count=%d duration_ms=%.2f",
			page, len(pageResp.Value), float64(time.Since(pageStarted))/float64(time.Millisecond))

		nextURL, err := parseNextLink(pageResp.NextLink)
		if err != nil {
			return nil, err
		}
		currentURL = nextURL
	}

	slices.SortStableFunc(items, func(a, b storage.FileItem) int {
		if a.IsDirectory != b.IsDirectory {
			if a.IsDirectory {
				return -1
			}
			return 1
		}
		return cmp.Compare(storage.CaseFold(a.Name), storage.CaseFold(b.Name))
	})
	return items, nil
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

func (d *Driver) isValidPaginationURL(raw string, visited map[string]struct{}) bool {
	if _, seen := visited[raw]; seen {
		return false
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return false
	}
	return parsed.Scheme == d.graphScheme &&
		parsed.Host == d.graphHost &&
		parsed.User == nil &&
		strings.HasPrefix(parsed.Path, d.graphPathPre)
}

// GetMetadata reads a single drive item's metadata by opaque ID.
func (d *Driver) GetMetadata(ctx context.Context, fileID string) (storage.FileItem, error) {
	endpoint := d.graphRoot + "/me/drive/items/" + cloud.PercentEncodeSegment(fileID)
	raw, err := d.getGraphItem(ctx, endpoint)
	if err != nil {
		return storage.FileItem{}, err
	}
	return raw.toFileItem()
}

// GetSingleMetadata reads a single drive item for direct single-item rename verification.
func (d *Driver) GetSingleMetadata(ctx context.Context, fileID string) (storage.RenameFile, error) {
	item, err := d.GetMetadata(ctx, fileID)
	if err != nil {
		return storage.RenameFile{}, err
	}
	return item.ToRenameFile(), nil
}

// GetMetadataMany fetches metadata for multiple file IDs via concurrent GetMetadata calls.
func (d *Driver) GetMetadataMany(ctx context.Context, fileIDs []string) ([]storage.FileItem, error) {
	items := make([]storage.FileItem, len(fileIDs))
	errs := make([]error, len(fileIDs))
	var next atomic.Int64
	var wg sync.WaitGroup
	for range min(len(fileIDs), ReadConcurrency) {
		wg.Go(func() {
			for ctx.Err() == nil {
				index := int(next.Add(1)) - 1
				if index >= len(fileIDs) {
					return
				}
				items[index], errs[index] = d.GetMetadata(ctx, fileIDs[index])
			}
		})
	}
	wg.Wait()
	if int(next.Load()) < len(fileIDs) {
		return nil, ctx.Err()
	}
	for _, err := range errs {
		if err != nil {
			return nil, err
		}
	}
	return items, nil
}

// Rename renames a single OneDrive item via direct PATCH.
func (d *Driver) Rename(ctx context.Context, fileID, newName string) (storage.FileItem, error) {
	if issue := ValidateName(newName); issue != nil {
		details := issue.Details()
		details["new_name"] = newName
		return storage.FileItem{}, &fault.Error{
			Code:    fault.Validation,
			Message: issue.Message,
			Details: details,
		}
	}
	endpoint := d.graphRoot + "/me/drive/items/" + cloud.PercentEncodeSegment(fileID)
	body, err := json.Marshal(map[string]string{"name": newName})
	if err != nil {
		return storage.FileItem{}, err
	}
	var item storage.FileItem
	_, err = d.client.Do(ctx, cloud.Request{
		Method: http.MethodPatch, URL: endpoint, Writing: true,
		Headers: map[string]string{"Content-Type": "application/json"}, Body: body,
		Accept: func(body []byte) error {
			var raw graphItem
			parseErr := cloud.DecodeJSONObject(body, &raw)
			if parseErr == nil {
				item, parseErr = raw.toFileItem()
			}
			if parseErr != nil || item.ID != fileID {
				return &fault.Error{
					Code: fault.RenameOutcomeUnknown, Message: "Microsoft Graph returned incomplete write metadata",
					Cause: parseErr,
				}
			}
			return nil
		},
	})
	return item, err
}

// RenameSingle renames a single item and returns RenameFile metadata.
func (d *Driver) RenameSingle(ctx context.Context, fileID, newName string) (storage.RenameFile, error) {
	item, err := d.Rename(ctx, fileID, newName)
	if err != nil {
		return storage.RenameFile{}, err
	}
	return item.ToRenameFile(), nil
}

func (d *Driver) RenameItem(ctx context.Context, source storage.FileItem, newName string) (storage.FileItem, error) {
	return d.Rename(ctx, source.ID, newName)
}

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

// compile-time interface assertion.
var _ storage.Driver = (*Driver)(nil)

// ErrMissingAuth indicates a driver was constructed without an AuthService.
var ErrMissingAuth = fmt.Errorf("onedrive driver requires an auth service")
