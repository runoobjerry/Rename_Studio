package cloud

import (
	"context"
	"sync"
	"sync/atomic"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/storage"
)

// DefaultReadConcurrency limits concurrent direct metadata reads per batch call.
const DefaultReadConcurrency = 3

// MapBounded runs fn concurrently across items with at most concurrency workers,
// preserving input order and returning early if ctx is canceled before all items start.
func MapBounded[In, Out any](
	ctx context.Context,
	items []In,
	concurrency int,
	fn func(context.Context, In) (Out, error),
) ([]Out, error) {
	if len(items) == 0 {
		return []Out{}, nil
	}
	if concurrency <= 0 {
		concurrency = 1
	}
	results := make([]Out, len(items))
	errs := make([]error, len(items))
	var next atomic.Int64
	var wg sync.WaitGroup
	for range min(len(items), concurrency) {
		wg.Go(func() {
			for ctx.Err() == nil {
				index := int(next.Add(1)) - 1
				if index >= len(items) {
					return
				}
				results[index], errs[index] = fn(ctx, items[index])
			}
		})
	}
	wg.Wait()
	if int(next.Load()) < len(items) {
		return nil, ctx.Err()
	}
	for _, err := range errs {
		if err != nil {
			return nil, err
		}
	}
	return results, nil
}

// DirectoryReadHandlers defines the four ID-addressed directory listing paths for a cloud driver.
type DirectoryReadHandlers struct {
	Verify func(ctx context.Context, loc storage.Location) (storage.DirectoryListing, error)
	Hint   func(ctx context.Context, loc storage.Location, hint *storage.DirectoryHint) (storage.DirectoryListing, error)
	Target func(ctx context.Context, target *storage.DirectoryAncestry) (storage.DirectoryListing, error)
	Live   func(ctx context.Context, loc storage.Location, lookup storage.AncestorLookup) (storage.DirectoryListing, error)
}

// DispatchDirectoryRead enforces ID-based addressing and routes a cloud directory read
// across verify, parent-hint, cached-target, and live ancestry resolution modes.
func DispatchDirectoryRead(
	ctx context.Context,
	pathErrMsg string,
	loc storage.Location,
	opts storage.DirectoryReadOptions,
	handlers DirectoryReadHandlers,
) (storage.DirectoryListing, error) {
	if loc.Kind == storage.LocationPath {
		return storage.DirectoryListing{}, &fault.Error{
			Code:    fault.Validation,
			Message: pathErrMsg,
		}
	}
	if opts.Verify {
		return handlers.Verify(ctx, loc)
	}
	if opts.Hint != nil {
		return handlers.Hint(ctx, loc, opts.Hint)
	}
	if opts.ReuseTarget && opts.AncestorLookup != nil {
		var target *storage.DirectoryAncestry
		if loc.Kind == storage.LocationID {
			target = opts.AncestorLookup(loc.Value, false)
		} else {
			target = opts.AncestorLookup("", true)
		}
		if target != nil && len(target.Chain) > 0 {
			return handlers.Target(ctx, target)
		}
	}
	return handlers.Live(ctx, loc, opts.AncestorLookup)
}

// KnownRoot returns cached root directory metadata when lookup has a non-empty root chain.
func KnownRoot(lookup storage.AncestorLookup) (storage.DirectoryMetadata, bool) {
	if lookup == nil {
		return storage.DirectoryMetadata{}, false
	}
	knownRoot := lookup("", true)
	if knownRoot == nil || len(knownRoot.Chain) == 0 {
		return storage.DirectoryMetadata{}, false
	}
	return storage.DirectoryMetadata{
		ID:      knownRoot.Chain[0].ID,
		Name:    knownRoot.Chain[0].Name,
		DriveID: storage.ClonePtr(knownRoot.DriveID),
	}, true
}
