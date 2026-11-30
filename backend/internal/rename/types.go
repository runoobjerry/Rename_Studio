// Package rename implements rename preview evaluation, snapshot storage,
// pre-write revalidation, concurrent batch execution with progress tracking,
// single-item direct rename, unknown write reconciliation, and cache coordination.
package rename

import (
	"context"
	"reflect"
	"slices"
	"time"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/directory"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/rules"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/storage"
)

// StorageManager is the narrow storage port required by rename services.
type StorageManager interface {
	ProviderDefinition(storageID string) (storage.ProviderDefinition, error)
	Revision(storageID string) (int, error)
	AcquireDriver(storageID string) (*storage.DriverLease, error)
	AcquireExecutionContext(ctx context.Context, storageID string, revision int) (*storage.ExecutionGuard, error)
}

// DirectoryService is the narrow directory port required by rename services.
type DirectoryService interface {
	ListDirectory(ctx context.Context, storageID string, loc storage.Location, opts directory.ListOptions) (storage.DirectoryListing, error)
	ListSiblings(ctx context.Context, storageID string, item storage.FileItem) ([]storage.FileItem, error)
	WithWrite(storageID string, revision int, scope *directory.RenameCacheScope, fn func() error) error
	InvalidateRename(storageID string, scope *directory.RenameCacheScope)
}

// RuleEngine validates and applies a sequence of rename rules to ordered items.
type RuleEngine interface {
	Apply(specs []rules.Spec, items []rules.Item) ([]string, error)
}

// RegistryEngine adapts *rules.Registry to RuleEngine.
type RegistryEngine struct {
	Registry *rules.Registry
}

// Apply compiles enabled rules once and applies them to items in order.
func (e RegistryEngine) Apply(specs []rules.Spec, items []rules.Item) ([]string, error) {
	chain, err := e.Registry.Prepare(specs)
	if err != nil {
		return nil, err
	}
	return chain.Apply(items)
}

// ItemStatus is the per-item outcome of a batch or single rename operation.
type ItemStatus string

const (
	StatusRenamed ItemStatus = "renamed"
	StatusSkipped ItemStatus = "skipped"
	StatusFailed  ItemStatus = "failed"
	StatusUnknown ItemStatus = "unknown"
)

// ExecutionStatus is the overall status of a batch or single rename response.
type ExecutionStatus string

const (
	ExecutionCompleted  ExecutionStatus = "completed"
	ExecutionIncomplete ExecutionStatus = "incomplete"
)

// Phase is the lifecycle stage of a batch execution progress record.
type Phase string

const (
	PhaseWaiting    Phase = "waiting"
	PhaseValidating Phase = "validating"
	PhaseRenaming   Phase = "renaming"
	PhaseFinished   Phase = "finished"
	PhaseFailed     Phase = "failed"
)

// PreviewRequest is the validated input to PreviewService.
type PreviewRequest struct {
	StorageID         string
	Location          *storage.Location
	FileIDs           []string
	Rules             []rules.Spec
	TargetName        *string
	PreviousPreviewID *string
}

// PreviewItem describes one item's evaluated target name and validation state.
type PreviewItem struct {
	FileID       string         `json:"file_id"`
	OriginalName string         `json:"original_name"`
	NewName      string         `json:"new_name"`
	Changed      bool           `json:"changed"`
	Valid        bool           `json:"valid"`
	Conflict     bool           `json:"conflict"`
	Error        *string        `json:"error"`
	Details      map[string]any `json:"details"`
}

// PreviewResponse is returned by preview creation and stored inside a snapshot.
type PreviewResponse struct {
	PreviewID string        `json:"preview_id"`
	ExpiresAt time.Time     `json:"expires_at"`
	Items     []PreviewItem `json:"items"`
	Valid     bool          `json:"valid"`
}

// ResultCounts aggregates per-item execution statuses.
type ResultCounts struct {
	Renamed int `json:"renamed"`
	Skipped int `json:"skipped"`
	Failed  int `json:"failed"`
	Unknown int `json:"unknown"`
}

// ExecuteItem is one per-item outcome in a batch rename execution response.
type ExecuteItem struct {
	FileID       string            `json:"file_id"`
	OriginalName string            `json:"original_name"`
	NewName      string            `json:"new_name"`
	Status       ItemStatus        `json:"status"`
	Error        *string           `json:"error"`
	ErrorCode    *fault.Code       `json:"error_code"`
	Details      map[string]any    `json:"details"`
	ActualName   *string           `json:"actual_name"`
	CurrentFile  *storage.FileItem `json:"current_file"`
}

// ExecuteResponse is the final response of POST /rename/execute.
type ExecuteResponse struct {
	PreviewID string          `json:"preview_id"`
	Status    ExecutionStatus `json:"status"`
	Counts    ResultCounts    `json:"counts"`
	Items     []ExecuteItem   `json:"items"`
}

// SingleExecuteRequest is the validated input to SingleRenameService.
type SingleExecuteRequest struct {
	OperationID  string
	FileID       string
	OriginalName string
	TargetName   string
	Revision     int
	Location     storage.Location
}

// SingleExecuteItem is the single per-item outcome in a single-item rename response.
type SingleExecuteItem struct {
	FileID       string              `json:"file_id"`
	OriginalName string              `json:"original_name"`
	NewName      string              `json:"new_name"`
	Status       ItemStatus          `json:"status"`
	Error        *string             `json:"error"`
	ErrorCode    *fault.Code         `json:"error_code"`
	Details      map[string]any      `json:"details"`
	ActualName   *string             `json:"actual_name"`
	CurrentFile  *storage.RenameFile `json:"current_file"`
}

// SingleExecuteResponse is the final response of POST /storages/{storage_id}/rename/single/execute.
type SingleExecuteResponse struct {
	OperationID string              `json:"operation_id"`
	Status      ExecutionStatus     `json:"status"`
	Counts      ResultCounts        `json:"counts"`
	Items       []SingleExecuteItem `json:"items"`
}

// Progress reports the current phase and finalized item count of a batch rename.
type Progress struct {
	PreviewID string  `json:"preview_id"`
	Total     int     `json:"total"`
	Processed int     `json:"processed"`
	Phase     Phase   `json:"phase"`
	Error     *string `json:"error"`
}

func cloneProgress(p Progress) Progress {
	return Progress{
		PreviewID: p.PreviewID,
		Total:     p.Total,
		Processed: p.Processed,
		Phase:     p.Phase,
		Error:     storage.ClonePtr(p.Error),
	}
}

func clonePreviewRequest(req PreviewRequest) PreviewRequest {
	return PreviewRequest{
		StorageID:  req.StorageID,
		Location:   storage.ClonePtr(req.Location),
		FileIDs:    slices.Clone(req.FileIDs),
		Rules:      slices.Clone(req.Rules),
		TargetName: storage.ClonePtr(req.TargetName),
	}
}

func clonePreviewItem(item PreviewItem) PreviewItem {
	return PreviewItem{
		FileID:       item.FileID,
		OriginalName: item.OriginalName,
		NewName:      item.NewName,
		Changed:      item.Changed,
		Valid:        item.Valid,
		Conflict:     item.Conflict,
		Error:        storage.ClonePtr(item.Error),
		Details:      cloneDetails(item.Details),
	}
}

func clonePreviewItems(items []PreviewItem) []PreviewItem {
	out := make([]PreviewItem, len(items))
	for i, item := range items {
		out[i] = clonePreviewItem(item)
	}
	return out
}

func clonePreviewResponse(resp PreviewResponse) PreviewResponse {
	return PreviewResponse{
		PreviewID: resp.PreviewID,
		ExpiresAt: resp.ExpiresAt,
		Items:     clonePreviewItems(resp.Items),
		Valid:     resp.Valid,
	}
}

func cloneFileItems(items []storage.FileItem) []storage.FileItem {
	out := make([]storage.FileItem, len(items))
	for i, item := range items {
		out[i] = storage.CloneFileItem(item)
	}
	return out
}

func cloneDetails(src map[string]any) map[string]any {
	if src == nil {
		return nil
	}
	dst := make(map[string]any, len(src))
	for k, v := range src {
		dst[k] = cloneDetailValue(v)
	}
	return dst
}

func cloneDetailValue(v any) any {
	switch val := v.(type) {
	case map[string]any:
		return cloneDetails(val)
	case []any:
		out := make([]any, len(val))
		for i, elem := range val {
			out[i] = cloneDetailValue(elem)
		}
		return out
	case []string:
		return slices.Clone(val)
	default:
		return val
	}
}

func equalPreviewItems(a, b []PreviewItem) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].FileID != b[i].FileID ||
			a[i].OriginalName != b[i].OriginalName ||
			a[i].NewName != b[i].NewName ||
			a[i].Changed != b[i].Changed ||
			a[i].Valid != b[i].Valid ||
			a[i].Conflict != b[i].Conflict ||
			!storage.EqualPtr(a[i].Error, b[i].Error) ||
			!reflect.DeepEqual(a[i].Details, b[i].Details) {
			return false
		}
	}
	return true
}

func countChanged(items []PreviewItem) int {
	n := 0
	for _, item := range items {
		if item.Changed {
			n++
		}
	}
	return n
}

func countsFromExecuteItems(items []ExecuteItem) ResultCounts {
	var counts ResultCounts
	for _, item := range items {
		addStatusCount(&counts, item.Status)
	}
	return counts
}

func countsFromSingleItems(items []SingleExecuteItem) ResultCounts {
	var counts ResultCounts
	for _, item := range items {
		addStatusCount(&counts, item.Status)
	}
	return counts
}

func addStatusCount(counts *ResultCounts, status ItemStatus) {
	switch status {
	case StatusRenamed:
		counts.Renamed++
	case StatusSkipped:
		counts.Skipped++
	case StatusFailed:
		counts.Failed++
	case StatusUnknown:
		counts.Unknown++
	}
}

func cloneFaultWithExecutionNotStarted(err error) error {
	var fe *fault.Error
	if !asFault(err, &fe) {
		return err
	}
	details := cloneDetails(fe.Details)
	if details == nil {
		details = make(map[string]any, 1)
	}
	details["execution_started"] = false
	return &fault.Error{
		Code:    fe.Code,
		Message: fe.Message,
		Details: details,
		Cause:   fe.Cause,
	}
}
