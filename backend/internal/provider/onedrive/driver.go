package onedrive

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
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
	ReadConcurrency = cloud.DefaultReadConcurrency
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
	return cloud.DispatchDirectoryRead(ctx, "OneDrive directories must be addressed by ID", loc, opts, cloud.DirectoryReadHandlers{
		Verify: d.readDirectoryVerify,
		Hint:   d.readDirectoryFromHint,
		Target: d.readDirectoryFromTarget,
		Live:   d.readDirectoryLive,
	})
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
	root, ok := cloud.KnownRoot(lookup)
	var err error
	if !ok {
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

	storage.SortFileItems(items)
	return items, nil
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
	return cloud.MapBounded(ctx, fileIDs, ReadConcurrency, d.GetMetadata)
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

// compile-time interface assertion.
var _ storage.Driver = (*Driver)(nil)

// ErrMissingAuth indicates a driver was constructed without an AuthService.
var ErrMissingAuth = fmt.Errorf("onedrive driver requires an auth service")
