package onedrive

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/logging"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/provider/cloud"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/storage"
)

const (
	// GraphRoot is the default Microsoft Graph v1.0 endpoint.
	GraphRoot = "https://graph.microsoft.com/v1.0"
	// MaxBatchSize preserves Microsoft Graph's 20-subrequest $batch ceiling.
	MaxBatchSize = 20
	// ReadConcurrency limits concurrent direct metadata reads in GetMetadataMany.
	ReadConcurrency = 3
	// WriteBatchConcurrency preserves the original 2-way concurrency for batch rename writes.
	WriteBatchConcurrency = 2
	// DriveItemSelect requests the exact fields required for OneDrive item mapping.
	DriveItemSelect = "id,name,parentReference,folder,root,size,lastModifiedDateTime"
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

func (d *Driver) ExecutionLimits() storage.ExecutionLimits {
	return storage.ExecutionLimits{
		BatchSize:   MaxBatchSize,
		Concurrency: WriteBatchConcurrency,
	}
}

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
			parts = append(parts, percentEncodeSegment(crumb.Name))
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
	dirID := target.Chain[len(target.Chain)-1].ID
	items, err := d.children(ctx, dirID)
	if err != nil {
		return storage.DirectoryListing{}, err
	}
	if err := checkAncestryChain(items, target.Chain); err != nil {
		return storage.DirectoryListing{}, err
	}

	canonical := storage.RootLocation()
	var parentLoc *storage.Location
	var parentPathPtr *string
	if len(target.Chain) > 1 {
		canonical = storage.IDLocation(dirID)
		pPath := encodeAncestryNames(target.Chain[1 : len(target.Chain)-1])
		parentPathPtr = &pPath
		pLoc := storage.RootLocation()
		if len(target.Chain) > 2 {
			pLoc = storage.IDLocation(target.Chain[len(target.Chain)-2].ID)
		}
		parentLoc = &pLoc
	}
	return storage.DirectoryListing{
		RootID:         target.Chain[0].ID,
		Provider:       ProviderType,
		Path:           encodeAncestryNames(target.Chain[1:]),
		ParentPath:     parentPathPtr,
		Location:       &canonical,
		ParentLocation: parentLoc,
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

	canonical := storage.RootLocation()
	if dir.ID != root.ID {
		canonical = storage.IDLocation(dir.ID)
	}
	var parentLoc *storage.Location
	if dir.ParentID != nil {
		p := storage.RootLocation()
		if *dir.ParentID != root.ID {
			p = storage.IDLocation(*dir.ParentID)
		}
		parentLoc = &p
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

	displayParent := dir.ParentPath
	if displayParent == "" && len(ancestry.Chain) > 2 {
		displayParent = encodeAncestryNames(ancestry.Chain[1 : len(ancestry.Chain)-1])
	}
	var displayPath string
	var parentPathPtr *string
	if parentLoc != nil {
		displayPath = strings.Trim(displayParent+"/"+dir.Name, "/")
		p := displayParent
		parentPathPtr = &p
	}

	items, err := d.children(ctx, dir.ID)
	if err != nil {
		return storage.DirectoryListing{}, err
	}
	if err := checkAncestryChain(items, ancestry.Chain); err != nil {
		return storage.DirectoryListing{}, err
	}

	dirID := dir.ID
	return storage.DirectoryListing{
		RootID:         root.ID,
		Provider:       ProviderType,
		Path:           displayPath,
		ParentPath:     parentPathPtr,
		Location:       &canonical,
		DirectoryID:    &dirID,
		DriveID:        storage.ClonePtr(root.DriveID),
		ParentLocation: parentLoc,
		Items:          items,
		Breadcrumbs:    ancestry.Breadcrumbs(),
	}, nil
}

func (d *Driver) getGraphItem(ctx context.Context, endpoint string) (graphItem, error) {
	var raw graphItem
	if err := d.client.DoJSON(ctx, http.MethodGet, endpoint, nil, false, &raw, nil); err != nil {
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
	endpoint := d.graphRoot + "/me/drive/items/" + percentEncodeSegment(directoryID)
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
		endpoint = "items/" + percentEncodeSegment(directoryID)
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

func checkAncestryChain(items []storage.FileItem, chain []storage.DirectoryAncestryNode) error {
	ancestors := make(map[string]struct{}, len(chain))
	for _, node := range chain {
		ancestors[node.ID] = struct{}{}
	}
	return checkDirectoryItems(items, ancestors)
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
		if err := d.client.DoJSON(ctx, http.MethodGet, currentURL, nil, false, &pageResp, nil); err != nil {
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
	endpoint := d.graphRoot + "/me/drive/items/" + percentEncodeSegment(fileID)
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

type metadataOutcome struct {
	item storage.FileItem
	err  error
}

// GetMetadataMany fetches metadata for multiple file IDs via concurrent GetMetadata calls.
func (d *Driver) GetMetadataMany(ctx context.Context, fileIDs []string) ([]storage.FileItem, error) {
	if len(fileIDs) == 0 {
		return []storage.FileItem{}, nil
	}
	outcomes, err := runBatches(ctx, fileIDs, 1, ReadConcurrency, func(chunk []string) metadataOutcome {
		item, err := d.GetMetadata(ctx, chunk[0])
		return metadataOutcome{item: item, err: err}
	})
	if err != nil {
		return nil, err
	}
	items := make([]storage.FileItem, len(outcomes))
	for i, out := range outcomes {
		if out.err != nil {
			return nil, out.err
		}
		items[i] = out.item
	}
	return items, nil
}

func (d *Driver) sendBatch(
	ctx context.Context,
	subReqs []batchSubRequest,
	budget *cloud.RetryBudget,
) (map[string]*batchSubResponse, int, error) {
	var envelope batchResponse
	if err := d.client.DoJSON(ctx, http.MethodPost, d.graphRoot+"/$batch", batchRequest{Requests: subReqs}, true, &envelope, budget); err != nil {
		return nil, 0, err
	}
	if envelope.Responses == nil {
		return nil, 0, &fault.Error{
			Code:    fault.RenameOutcomeUnknown,
			Message: "Microsoft Graph returned an invalid write batch response",
		}
	}
	attempt := budget.Used - 1
	d.client.RecordBatchThrottle(envelope.Responses, attempt)
	return indexBatchResponses(envelope.Responses), attempt, nil
}

func (d *Driver) waitBatchRetry(
	ctx context.Context,
	label string,
	count int,
	retryAfter time.Duration,
	retryAuth bool,
) error {
	d.client.Log(slog.LevelDebug, "%s item_count=%d retry_after_ms=%.0f",
		label, count, float64(retryAfter)/float64(time.Millisecond))
	if retryAfter > 0 {
		if err := d.client.Clock().Sleep(ctx, retryAfter); err != nil {
			return err
		}
	}
	if retryAuth {
		if _, err := d.client.Auth().AccessToken(ctx, true); err != nil {
			return err
		}
	}
	return nil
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
	endpoint := d.graphRoot + "/me/drive/items/" + percentEncodeSegment(fileID)
	var raw graphItem
	err := d.client.DoJSON(ctx, http.MethodPatch, endpoint, map[string]string{"name": newName}, true, &raw, nil)
	if err != nil {
		return storage.FileItem{}, err
	}
	item, err := raw.toFileItem()
	if err != nil {
		return storage.FileItem{}, &fault.Error{
			Code:    fault.RenameOutcomeUnknown,
			Message: "Microsoft Graph returned incomplete write metadata",
			Cause:   err,
		}
	}
	return item, nil
}

// RenameSingle renames a single item and returns RenameFile metadata.
func (d *Driver) RenameSingle(ctx context.Context, fileID, newName string) (storage.RenameFile, error) {
	item, err := d.Rename(ctx, fileID, newName)
	if err != nil {
		return storage.RenameFile{}, err
	}
	return item.ToRenameFile(), nil
}

// RenameMany renames items in Graph $batch requests of up to 20 items with 2-way concurrency.
func (d *Driver) RenameMany(ctx context.Context, reqs []storage.RenameRequest) map[string]storage.RenameOutcome {
	if len(reqs) == 0 {
		return map[string]storage.RenameOutcome{}
	}
	chunkResults, err := runBatches(ctx, reqs, MaxBatchSize, WriteBatchConcurrency, func(chunk []storage.RenameRequest) map[string]storage.RenameOutcome {
		return d.renameBatch(ctx, chunk, &cloud.RetryBudget{})
	})
	merged := make(map[string]storage.RenameOutcome, len(reqs))
	for _, res := range chunkResults {
		maps.Copy(merged, res)
	}
	if err != nil {
		for _, req := range reqs[len(chunkResults)*MaxBatchSize:] {
			merged[req.FileID] = storage.RenameOutcome{Err: err}
		}
	}
	return merged
}

func (d *Driver) renameBatch(
	ctx context.Context,
	reqs []storage.RenameRequest,
	budget *cloud.RetryBudget,
) map[string]storage.RenameOutcome {
	results := make(map[string]storage.RenameOutcome, len(reqs))
	valid := make([]storage.RenameRequest, 0, len(reqs))
	for _, req := range reqs {
		if issue := ValidateName(req.NewName); issue != nil {
			details := issue.Details()
			details["new_name"] = req.NewName
			results[req.FileID] = storage.RenameOutcome{
				Err: &fault.Error{
					Code:    fault.Validation,
					Message: issue.Message,
					Details: details,
				},
			}
		} else {
			valid = append(valid, req)
		}
	}
	if len(valid) == 0 {
		return results
	}

	subReqs := make([]batchSubRequest, len(valid))
	for i, req := range valid {
		subReqs[i] = batchSubRequest{
			ID:      strconv.Itoa(i),
			Method:  http.MethodPatch,
			URL:     "/me/drive/items/" + percentEncodeSegment(req.FileID),
			Headers: map[string]string{"Content-Type": "application/json"},
			Body:    map[string]string{"name": req.NewName},
		}
	}
	byIndex, attempt, err := d.sendBatch(ctx, subReqs, budget)
	if err != nil {
		for _, req := range valid {
			results[req.FileID] = storage.RenameOutcome{Err: err}
		}
		return results
	}

	var retry []storage.RenameRequest
	retryAuth := false
	var retryAfter time.Duration

	for i, req := range valid {
		sub, found := byIndex[strconv.Itoa(i)]
		if !found {
			results[req.FileID] = storage.RenameOutcome{
				Err: &fault.Error{Code: fault.RenameOutcomeUnknown, Message: "Microsoft Graph omitted a write response"},
			}
			continue
		}
		status, statusOK := sub.statusCode()
		if !statusOK {
			results[req.FileID] = storage.RenameOutcome{
				Err: &fault.Error{Code: fault.RenameOutcomeUnknown, Message: "Microsoft Graph returned an invalid write response"},
			}
			continue
		}
		switch {
		case status >= 200 && status < 300:
			results[req.FileID] = decodeWriteItemOutcome(sub.Body, req.NewName)
		case status == http.StatusRequestTimeout || status >= 500:
			mapped := MapGraphError(status, ExtractGraphCodes(sub.Body))
			results[req.FileID] = storage.RenameOutcome{
				Err: &fault.Error{
					Code:    fault.RenameOutcomeUnknown,
					Message: "Remote write outcome is unknown",
					Details: mapped.Details,
				},
			}
		case status == http.StatusTooManyRequests && budget.Available():
			results[req.FileID] = storage.RenameOutcome{Err: MapGraphError(status, ExtractGraphCodes(sub.Body))}
			retry = append(retry, req)
		case status == http.StatusUnauthorized && budget.Available():
			results[req.FileID] = storage.RenameOutcome{Err: MapGraphError(status, ExtractGraphCodes(sub.Body))}
			retry = append(retry, req)
			retryAuth = true
			retryAfter = max(retryAfter, cloud.BackoffDelay(attempt))
		default:
			results[req.FileID] = storage.RenameOutcome{Err: MapGraphError(status, ExtractGraphCodes(sub.Body))}
		}
	}

	if len(retry) > 0 && !hasUnknownOutcome(results) {
		// An uncertain part goes to reconciliation before any more writes are sent.
		// Only explicitly refused (429/401) sub-requests are retried; succeeded items are never replayed.
		if err := d.waitBatchRetry(ctx, "Retrying explicitly refused provider writes", len(retry), retryAfter, retryAuth); err != nil {
			for _, req := range retry {
				results[req.FileID] = storage.RenameOutcome{Err: err}
			}
			return results
		}
		maps.Copy(results, d.renameBatch(ctx, retry, budget))
	}
	return results
}

func decodeWriteItemOutcome(body json.RawMessage, expectedName string) storage.RenameOutcome {
	var raw graphItem
	if err := decodeJSONObjectInto(body, &raw); err != nil {
		return storage.RenameOutcome{
			Err: &fault.Error{
				Code:    fault.RenameOutcomeUnknown,
				Message: "Microsoft Graph returned incomplete write metadata",
				Cause:   err,
			},
		}
	}
	current, itemErr := raw.toFileItem()
	if itemErr != nil {
		return storage.RenameOutcome{
			Err: &fault.Error{
				Code:    fault.RenameOutcomeUnknown,
				Message: "Microsoft Graph returned incomplete write metadata",
				Cause:   itemErr,
			},
		}
	}
	if current.Name != expectedName {
		return storage.RenameOutcome{
			Err: &fault.Error{
				Code:    fault.Provider,
				Message: "Rename target was not reached; current name was verified",
				Details: map[string]any{"actual_name": current.Name},
			},
		}
	}
	return storage.RenameOutcome{File: &current}
}

func hasUnknownOutcome(outcomes map[string]storage.RenameOutcome) bool {
	for _, out := range outcomes {
		var fe *fault.Error
		if out.Err != nil && errors.As(out.Err, &fe) && fe.Code == fault.RenameOutcomeUnknown {
			return true
		}
	}
	return false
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

	return storage.FileItem{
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

func indexBatchResponses(rawResponses []*batchSubResponse) map[string]*batchSubResponse {
	byIndex := make(map[string]*batchSubResponse, len(rawResponses))
	for _, sub := range rawResponses {
		if sub == nil {
			continue
		}
		if id, ok := sub.idString(); ok {
			byIndex[id] = sub
		}
	}
	return byIndex
}

// percentEncodeSegment matches Python's urllib.parse.quote(value, safe=""):
// only RFC 3986 unreserved characters (A-Z, a-z, 0-9, '-', '.', '_', '~') remain unescaped.
func percentEncodeSegment(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	const hexDigits = "0123456789ABCDEF"
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') ||
			c == '-' || c == '.' || c == '_' || c == '~' {
			b.WriteByte(c)
		} else {
			b.WriteByte('%')
			b.WriteByte(hexDigits[c>>4])
			b.WriteByte(hexDigits[c&0x0F])
		}
	}
	return b.String()
}

func encodeAncestryNames(nodes []storage.DirectoryAncestryNode) string {
	if len(nodes) == 0 {
		return ""
	}
	parts := make([]string, len(nodes))
	for i, node := range nodes {
		parts[i] = percentEncodeSegment(node.Name)
	}
	return strings.Join(parts, "/")
}

// runBatches dispatches chunks of batchSize to idle workers and waits for every dispatched batch to finish.
// Results retain dispatch order, even when workers finish out of order.
func runBatches[In, Out any](
	ctx context.Context,
	items []In,
	batchSize int,
	concurrency int,
	process func([]In) Out,
) ([]Out, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(items) <= batchSize {
		return []Out{process(items)}, nil
	}
	count := (len(items) + batchSize - 1) / batchSize
	results := make([]Out, count)
	next, stop := iter.Pull(slices.Chunk(items, batchSize))
	defer stop()
	var dispatchMu sync.Mutex
	dispatched := 0
	takeBatch := func() (int, []In, bool) {
		dispatchMu.Lock()
		defer dispatchMu.Unlock()
		if ctx.Err() != nil {
			return 0, nil, false
		}
		chunk, ok := next()
		if !ok {
			return 0, nil, false
		}
		index := dispatched
		dispatched++
		return index, chunk, true
	}
	var wg sync.WaitGroup
	for range min(count, concurrency) {
		wg.Go(func() {
			for {
				index, chunk, ok := takeBatch()
				if !ok {
					return
				}
				results[index] = process(chunk)
			}
		})
	}
	wg.Wait()
	if dispatched < count {
		return results[:dispatched], ctx.Err()
	}
	return results, nil
}

// compile-time interface assertion.
var _ storage.Driver = (*Driver)(nil)

// ErrMissingAuth indicates a driver was constructed without an AuthService.
var ErrMissingAuth = fmt.Errorf("onedrive driver requires an auth service")
