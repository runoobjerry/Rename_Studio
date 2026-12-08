package baidunetdisk

import (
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
	"time"

	"github.com/runoobjerry/Rename_Studio/backend/internal/fault"
	"github.com/runoobjerry/Rename_Studio/backend/internal/logging"
	"github.com/runoobjerry/Rename_Studio/backend/internal/provider/cloud"
	"github.com/runoobjerry/Rename_Studio/backend/internal/storage"
)

const (
	// APIRoot is the default Baidu Netdisk XPan REST API base URL.
	APIRoot = "https://pan.baidu.com/rest/2.0"

	// DefaultListPageLimit is the maximum page size supported by xpan/file?method=list.
	DefaultListPageLimit = 1000

	// FileMetasBatchSize is the maximum number of fs_ids accepted per filemetas request.
	FileMetasBatchSize = 100
)

// ErrMissingAuth indicates a driver was constructed without a TokenSource.
var ErrMissingAuth = errors.New("baidu netdisk driver requires an auth service")

// DriverOptions configures optional endpoints and collaborators for Baidu Netdisk Driver.
type DriverOptions struct {
	APIRoot       string
	ListPageLimit int
	HTTPClient    *http.Client
	Timeout       time.Duration
	Clock         cloud.Clock
	Logger        *logging.Logger
}

// Driver implements storage.Driver for Baidu Netdisk using path-addressed directories
// and stable fs_id file identities.
type Driver struct {
	client    *Client
	apiRoot   string
	pageLimit int
}

// NewDriver constructs a Baidu Netdisk storage driver.
func NewDriver(tokens storage.TokenSource, opts DriverOptions) *Driver {
	root := cmp.Or(strings.TrimRight(opts.APIRoot, "/"), APIRoot)
	parsed, err := url.Parse(root)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		panic(fmt.Sprintf("baidunetdisk: invalid APIRoot %q", root))
	}
	pageLimit := opts.ListPageLimit
	if pageLimit <= 0 || pageLimit > DefaultListPageLimit {
		pageLimit = DefaultListPageLimit
	}
	return &Driver{
		client: NewClient(tokens, ClientOptions{
			HTTPClient: opts.HTTPClient,
			Timeout:    opts.Timeout,
			Clock:      opts.Clock,
			Logger:     opts.Logger,
		}),
		apiRoot:   root,
		pageLimit: pageLimit,
	}
}

func (d *Driver) ProviderType() string { return ProviderType }

// NormalizeName folds case because Baidu Netdisk filenames are treated case-insensitively.
func (d *Driver) NormalizeName(name string) string {
	return storage.CaseFold(name)
}

func (d *Driver) ValidateTargetName(item storage.FileItem, name string) *storage.NameValidationIssue {
	return ValidateTargetName(item, name)
}

func (d *Driver) Close() error {
	return d.client.Close()
}

// ReadDirectory lists all direct children of a root or path-addressed Baidu Netdisk directory.
func (d *Driver) ReadDirectory(
	ctx context.Context,
	loc storage.Location,
	_ storage.DirectoryReadOptions,
) (storage.DirectoryListing, error) {
	var relPath string
	switch loc.Kind {
	case storage.LocationRoot:
		if loc.Value != "" {
			return storage.DirectoryListing{}, &fault.Error{
				Code:    fault.Validation,
				Message: "Root location must not include a value",
			}
		}
	case storage.LocationPath:
		normalized, err := normalizeBaiduPath(loc.Value)
		if err != nil {
			return storage.DirectoryListing{}, err
		}
		relPath = normalized
	default:
		return storage.DirectoryListing{}, &fault.Error{
			Code:    fault.Validation,
			Message: "Baidu Netdisk directories must be addressed by path",
		}
	}

	items, err := d.listChildren(ctx, relPath)
	if err != nil {
		return storage.DirectoryListing{}, err
	}

	canonical := locationForRelPath(relPath)
	var parentPath *string
	var parentLoc *storage.Location
	if relPath != "" {
		parentRel := splitParentRel(relPath)
		parentPath = &parentRel
		parentLoc = new(locationForRelPath(parentRel))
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

func (d *Driver) listChildren(ctx context.Context, relPath string) ([]storage.FileItem, error) {
	apiDir := "/" + relPath
	items := []storage.FileItem{}
	seenIDs := make(map[string]struct{})
	start := 0

	for {
		params := url.Values{
			"method": {"list"},
			"dir":    {apiDir},
			"start":  {strconv.Itoa(start)},
			"limit":  {strconv.Itoa(d.pageLimit)},
			"order":  {"name"},
			"desc":   {"0"},
			"web":    {"web"},
		}
		resp, err := d.client.Do(ctx, cloud.Request{
			Method: http.MethodGet,
			URL:    d.apiRoot + "/xpan/file?" + params.Encode(),
		})
		if err != nil {
			return nil, err
		}

		var page listResponse
		if err := cloud.DecodeJSONObject(resp.Body, &page); err != nil {
			return nil, &fault.Error{
				Code:    fault.Provider,
				Message: "Baidu Netdisk returned invalid directory data",
				Details: map[string]any{"provider_type": ProviderType},
			}
		}
		for _, entry := range page.List {
			item, err := fileItemFromListEntry(entry, relPath)
			if err != nil {
				return nil, err
			}
			if _, dup := seenIDs[item.ID]; dup {
				return nil, storage.NewDirectoryMetadataConflict("Baidu Netdisk directory changed during listing; refresh it")
			}
			seenIDs[item.ID] = struct{}{}
			items = append(items, item)
		}
		// Baidu xpan/file?method=list does not return has_more; a short page ends pagination.
		if len(page.List) < d.pageLimit {
			break
		}
		start += len(page.List)
	}

	storage.SortFileItems(items)
	return items, nil
}

// GetMetadata reads a single Baidu Netdisk item's metadata by fs_id.
func (d *Driver) GetMetadata(ctx context.Context, fileID string) (storage.FileItem, error) {
	items, err := d.GetMetadataMany(ctx, []string{fileID})
	if err != nil {
		return storage.FileItem{}, err
	}
	return items[0], nil
}

// GetMetadataMany fetches metadata for one or more fs_ids in batches of 100, preserving input order.
func (d *Driver) GetMetadataMany(ctx context.Context, fileIDs []string) ([]storage.FileItem, error) {
	if len(fileIDs) == 0 {
		return []storage.FileItem{}, nil
	}

	parsed := make([]int64, len(fileIDs))
	unique := make([]int64, 0, len(fileIDs))
	seen := make(map[int64]struct{}, len(fileIDs))
	for i, rawID := range fileIDs {
		id, err := parseFSID(rawID)
		if err != nil {
			return nil, err
		}
		parsed[i] = id
		if _, dup := seen[id]; !dup {
			seen[id] = struct{}{}
			unique = append(unique, id)
		}
	}

	byID := make(map[int64]storage.FileItem, len(unique))
	for batch := range slices.Chunk(unique, FileMetasBatchSize) {
		if err := d.fetchFileMetasBatch(ctx, batch, byID); err != nil {
			return nil, err
		}
	}

	result := make([]storage.FileItem, len(fileIDs))
	for i, id := range parsed {
		item, ok := byID[id]
		if !ok {
			return nil, &fault.Error{
				Code:    fault.NotFound,
				Message: "Baidu Netdisk item is missing or inaccessible",
				Details: map[string]any{"provider_type": ProviderType},
			}
		}
		result[i] = storage.CloneFileItem(item)
	}
	return result, nil
}

func (d *Driver) fetchFileMetasBatch(
	ctx context.Context,
	fsIDs []int64,
	out map[int64]storage.FileItem,
) error {
	encodedIDs, err := json.Marshal(fsIDs)
	if err != nil {
		return err
	}
	params := url.Values{
		"method": {"filemetas"},
		"fsids":  {string(encodedIDs)},
		"dlink":  {"0"},
	}
	resp, err := d.client.Do(ctx, cloud.Request{
		Method: http.MethodGet,
		URL:    d.apiRoot + "/xpan/multimedia?" + params.Encode(),
	})
	if err != nil {
		return err
	}

	var metas fileMetasResponse
	if err := cloud.DecodeJSONObject(resp.Body, &metas); err != nil {
		return &fault.Error{
			Code:    fault.Provider,
			Message: "Baidu Netdisk returned invalid item metadata",
			Details: map[string]any{"provider_type": ProviderType},
		}
	}
	for _, entry := range metas.List {
		item, err := fileItemFromMeta(entry)
		if err != nil {
			return err
		}
		out[entry.FSID] = item
	}
	return nil
}

// GetSingleMetadata reads confirmed metadata for direct single-item verification.
func (d *Driver) GetSingleMetadata(ctx context.Context, fileID string) (storage.RenameFile, error) {
	item, err := d.GetMetadata(ctx, fileID)
	if err != nil {
		return storage.RenameFile{}, err
	}
	return item.ToRenameFile(), nil
}

// RenameSingle resolves current path by fs_id, executes a no-overwrite rename,
// and verifies the renamed item's metadata via filemetas.
func (d *Driver) RenameSingle(ctx context.Context, fileID, newName string) (storage.RenameFile, error) {
	if issue := ValidateName(newName); issue != nil {
		return storage.RenameFile{}, &fault.Error{
			Code:    fault.Validation,
			Message: issue.Message,
			Details: issue.Details(),
		}
	}
	current, err := d.GetMetadata(ctx, fileID)
	if err != nil {
		return storage.RenameFile{}, err
	}
	if issue := validateNameInContext(current, newName); issue != nil {
		return storage.RenameFile{}, &fault.Error{
			Code:    fault.Validation,
			Message: issue.Message,
			Details: issue.Details(),
		}
	}
	if err := d.renamePath(ctx, "/"+current.Path, newName); err != nil {
		return storage.RenameFile{}, err
	}
	confirmed, err := d.GetSingleMetadata(ctx, fileID)
	if err != nil {
		return storage.RenameFile{}, &fault.Error{
			Code:    fault.RenameOutcomeUnknown,
			Message: "Baidu Netdisk could not confirm the renamed item; verify metadata before continuing",
			Details: map[string]any{"provider_type": ProviderType},
			Cause:   err,
		}
	}
	return confirmed, nil
}

// RenameItem renames a verified batch item using its live path without issuing an extra
// post-write filemetas request on synchronous success.
func (d *Driver) RenameItem(ctx context.Context, source storage.FileItem, newName string) (storage.FileItem, error) {
	if issue := ValidateTargetName(source, newName); issue != nil {
		return storage.FileItem{}, &fault.Error{
			Code:    fault.Validation,
			Message: issue.Message,
			Details: issue.Details(),
		}
	}
	if err := d.renamePath(ctx, "/"+source.Path, newName); err != nil {
		return storage.FileItem{}, err
	}

	updated := storage.CloneFileItem(source)
	updated.Name = newName
	updated.Path = joinRelativePath(source.ParentPath, newName)
	updated.Location = new(locationForRelPath(updated.Path))
	return updated, nil
}

func (d *Driver) renamePath(ctx context.Context, apiPath, newName string) error {
	fileListJSON, err := json.Marshal([]fileManagerRenameEntry{{
		Path:    apiPath,
		NewName: newName,
	}})
	if err != nil {
		return err
	}
	form := url.Values{
		"async":    {"0"},
		"ondup":    {"fail"},
		"filelist": {string(fileListJSON)},
	}
	query := url.Values{
		"method": {"filemanager"},
		"opera":  {"rename"},
	}

	_, err = d.client.Do(ctx, cloud.Request{
		Method:  http.MethodPost,
		URL:     d.apiRoot + "/xpan/file?" + query.Encode(),
		Writing: true,
		Headers: map[string]string{
			"Content-Type": "application/x-www-form-urlencoded",
		},
		Body: []byte(form.Encode()),
		Accept: func(body []byte) error {
			var res fileManagerResponse
			if parseErr := cloud.DecodeJSONObject(body, &res); parseErr != nil {
				return &fault.Error{
					Code:    fault.RenameOutcomeUnknown,
					Message: "Baidu Netdisk returned invalid write metadata",
					Details: map[string]any{"provider_type": ProviderType},
					Cause:   parseErr,
				}
			}
			if res.TaskID != 0 {
				return &fault.Error{
					Code:    fault.RenameOutcomeUnknown,
					Message: "Baidu Netdisk queued the rename asynchronously; verify metadata before continuing",
					Details: map[string]any{"provider_type": ProviderType},
					Cause:   fault.ErrWriteMayStillCommit,
				}
			}
			return nil
		},
	})
	return err
}

// compile-time interface assertion.
var _ storage.Driver = (*Driver)(nil)
