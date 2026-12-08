package directory

import (
	"log/slog"
	"maps"
	"math"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/runoobjerry/Rename_Studio/backend/internal/config"
	"github.com/runoobjerry/Rename_Studio/backend/internal/logging"
	"github.com/runoobjerry/Rename_Studio/backend/internal/storage"
)

const (
	defaultTTLSeconds      = 600.0
	defaultEmptyTTLSeconds = 30.0
	defaultMaxEntries      = 64
)

var _ storage.CacheInvalidator = (*Cache)(nil)

// DirectoryKey uniquely isolates cached directory listings by connection,
// connection revision, and canonical location.
type DirectoryKey struct {
	StorageID string
	Revision  int
	Location  storage.Location
}

type ancestorIndexKey struct {
	StorageID string
	Revision  int
	IsRoot    bool
	FolderID  string
}

// CacheOptions configures optional Cache collaborators.
type CacheOptions struct {
	Now    func() time.Time
	Logger *logging.Logger
}

// Cache stores directory listings in memory with per-entry TLRU eviction,
// root-ID aliasing, ancestor reverse indexing, generation fencing, and
// write-time parent patching.
//
// Cache.mu is also the shared synchronization boundary for DirectoryService's
// in-flight reads, waiter counts, generation checks, and publication guards.
type Cache struct {
	mu          sync.Mutex
	ttl         time.Duration
	emptyTTL    time.Duration
	nowFn       func() time.Time
	logger      *logging.Logger
	store       *tlruStore
	ancestors   map[ancestorIndexKey]map[DirectoryKey]struct{}
	generations map[string]uint64
	seq         uint64
}

// NewCache creates a DirectoryCache from cache.toml settings.
// Zero or non-positive settings fields fall back to baseline defaults.
func NewCache(settings config.CacheSettings, opts CacheOptions) *Cache {
	ttl := secondsToDuration(settings.TTL, defaultTTLSeconds)
	emptyTTL := secondsToDuration(settings.EmptyTTL, defaultEmptyTTLSeconds)
	maxEntries := settings.MaxEntries
	if maxEntries <= 0 {
		maxEntries = defaultMaxEntries
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	c := &Cache{
		ttl:         ttl,
		emptyTTL:    emptyTTL,
		nowFn:       nowFn,
		logger:      opts.Logger,
		ancestors:   make(map[ancestorIndexKey]map[DirectoryKey]struct{}),
		generations: make(map[string]uint64),
	}
	c.store = newTLRUStore(maxEntries, c.unindexLocked)
	return c
}

func secondsToDuration(seconds, fallback float64) time.Duration {
	if seconds <= 0 || math.IsNaN(seconds) || math.IsInf(seconds, 0) {
		seconds = fallback
	}
	return time.Duration(seconds * float64(time.Second))
}

func (c *Cache) now() time.Time {
	return c.nowFn()
}

func (c *Cache) log(level slog.Level, format string, args ...any) {
	if c.logger != nil {
		c.logger.Printf(level, "Cache", format, args...)
	}
}

func (c *Cache) unindexLocked(entry *cacheEntry) {
	if entry.ancestry == nil {
		return
	}
	c.removeAncestorRefLocked(ancestorIndexKey{
		StorageID: entry.key.StorageID,
		Revision:  entry.key.Revision,
		IsRoot:    true,
	}, entry.key)
	for _, node := range entry.ancestry.Chain {
		c.removeAncestorRefLocked(ancestorIndexKey{
			StorageID: entry.key.StorageID,
			Revision:  entry.key.Revision,
			FolderID:  node.ID,
		}, entry.key)
	}
}

func (c *Cache) removeAncestorRefLocked(idxKey ancestorIndexKey, dirKey DirectoryKey) {
	refs, ok := c.ancestors[idxKey]
	if !ok {
		return
	}
	delete(refs, dirKey)
	if len(refs) == 0 {
		delete(c.ancestors, idxKey)
	}
}

func (c *Cache) indexLocked(entry *cacheEntry) {
	if entry.ancestry == nil {
		return
	}
	c.addAncestorRefLocked(ancestorIndexKey{
		StorageID: entry.key.StorageID,
		Revision:  entry.key.Revision,
		IsRoot:    true,
	}, entry.key)
	for _, node := range entry.ancestry.Chain {
		c.addAncestorRefLocked(ancestorIndexKey{
			StorageID: entry.key.StorageID,
			Revision:  entry.key.Revision,
			FolderID:  node.ID,
		}, entry.key)
	}
}

func (c *Cache) addAncestorRefLocked(idxKey ancestorIndexKey, dirKey DirectoryKey) {
	refs := c.ancestors[idxKey]
	if refs == nil {
		refs = make(map[DirectoryKey]struct{})
		c.ancestors[idxKey] = refs
	}
	refs[dirKey] = struct{}{}
}

func (c *Cache) storeLocked(entry *cacheEntry, now time.Time) {
	if !c.store.put(entry, now) {
		return
	}
	c.indexLocked(entry)
}

func (c *Cache) findLocked(key DirectoryKey, now time.Time, touchLRU bool) (DirectoryKey, *cacheEntry) {
	c.store.expire(now)
	entry := c.store.lookup(key, touchLRU)
	if entry == nil && key.Location.Kind == storage.LocationID {
		// Providers represent canonical root as RootLocation even for an explicit root ID request.
		rootKey := DirectoryKey{
			StorageID: key.StorageID,
			Revision:  key.Revision,
			Location:  storage.RootLocation(),
		}
		if root := c.store.lookup(rootKey, false); root != nil && root.directoryID == key.Location.Value {
			if touchLRU {
				c.store.touch(root)
			}
			return rootKey, root
		}
	}
	return key, entry
}

// Get returns a cloned cached DirectoryListing if present and unexpired.
func (c *Cache) Get(key DirectoryKey) (storage.DirectoryListing, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.getLocked(key, c.now())
}

func (c *Cache) getLocked(key DirectoryKey, now time.Time) (storage.DirectoryListing, bool) {
	_, entry := c.findLocked(key, now, true)
	if entry == nil {
		return storage.DirectoryListing{}, false
	}
	out := storage.CloneDirectoryListing(entry.listing)
	if entry.ancestry != nil && len(entry.ancestry.Chain) > 0 {
		out.RootID = entry.ancestry.Chain[0].ID
	}
	return out, true
}

// ExpiresAt reports the expiration deadline of a cached directory listing, if present.
func (c *Cache) ExpiresAt(key DirectoryKey) (time.Time, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.expiresAtLocked(key, c.now())
}

func (c *Cache) expiresAtLocked(key DirectoryKey, now time.Time) (time.Time, bool) {
	_, entry := c.findLocked(key, now, false)
	if entry == nil {
		return time.Time{}, false
	}
	return entry.expiresAt, true
}

// Put stores a directory listing with empty/non-empty TTL capped by expiresAt if provided.
func (c *Cache) Put(key DirectoryKey, listing storage.DirectoryListing, expiresAt *time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.putLocked(key, listing, expiresAt, c.now())
}

func (c *Cache) putLocked(key DirectoryKey, listing storage.DirectoryListing, expiresAt *time.Time, now time.Time) {
	ttl := c.ttl
	if len(listing.Items) == 0 {
		ttl = c.emptyTTL
	}
	deadline := now.Add(ttl)
	if expiresAt != nil && expiresAt.Before(deadline) {
		deadline = *expiresAt
	}
	cloned := storage.CloneDirectoryListing(listing)
	dirID := ""
	if cloned.DirectoryID != nil {
		dirID = *cloned.DirectoryID
	}
	ancestry := listingAncestry(cloned)
	c.seq++
	entry := &cacheEntry{
		key:         key,
		listing:     cloned,
		expiresAt:   deadline,
		directoryID: dirID,
		parent:      cloned.ParentLocation,
		ancestry:    ancestry,
		recordedAt:  now,
		recordedSeq: c.seq,
		heapIdx:     -1,
	}
	c.storeLocked(entry, now)
}

// Ancestor returns the newest valid cached ancestry prefix ending at folderID (or root when isRoot is true).
func (c *Cache) Ancestor(storageID string, revision int, folderID string, isRoot bool) *storage.DirectoryAncestry {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ancestorLocked(storageID, revision, folderID, isRoot, c.now())
}

func (c *Cache) ancestorLocked(
	storageID string,
	revision int,
	folderID string,
	isRoot bool,
	now time.Time,
) *storage.DirectoryAncestry {
	c.store.expire(now)
	idxKey := ancestorIndexKey{
		StorageID: storageID,
		Revision:  revision,
		IsRoot:    isRoot,
	}
	if !isRoot {
		idxKey.FolderID = folderID
	}
	refs := c.ancestors[idxKey]
	if len(refs) == 0 {
		return nil
	}

	var bestEntry *cacheEntry
	var bestLen int
	for k := range refs {
		entry := c.store.lookup(k, true)
		length := 1
		if !isRoot {
			for i, node := range entry.ancestry.Chain {
				if node.ID == folderID {
					length = i + 1
					break
				}
			}
		}
		if bestEntry == nil ||
			entry.recordedAt.After(bestEntry.recordedAt) ||
			(entry.recordedAt.Equal(bestEntry.recordedAt) && entry.recordedSeq > bestEntry.recordedSeq) {
			bestEntry = entry
			bestLen = length
		}
	}
	exp := bestEntry.expiresAt
	return &storage.DirectoryAncestry{
		Chain:     slices.Clone(bestEntry.ancestry.Chain[:bestLen]),
		DriveID:   storage.ClonePtr(bestEntry.ancestry.DriveID),
		ExpiresAt: &exp,
	}
}

func (c *Cache) generationLocked(storageID string) uint64 {
	gen, ok := c.generations[storageID]
	if !ok {
		c.generations[storageID] = 0
		return 0
	}
	return gen
}

func (c *Cache) advanceGenerationLocked(storageID string) uint64 {
	gen := c.generations[storageID] + 1
	c.generations[storageID] = gen
	return gen
}

func (c *Cache) invalidateLocked(storageID string, now time.Time) {
	for _, entry := range c.store.entriesForStorage(storageID, now) {
		c.store.deleteEntry(entry)
	}
}

// InvalidateConnection removes all cached listings for storageID and advances its generation
// so in-flight reads cannot repopulate invalidated cache state.
func (c *Cache) InvalidateConnection(storageID string) {
	c.mu.Lock()
	c.invalidateLocked(storageID, c.now())
	c.advanceGenerationLocked(storageID)
	c.mu.Unlock()
	c.log(slog.LevelDebug, "Connection directory cache invalidated scope=connection storage_id=%s", storageID)
}

// InvalidateRenameResources removes cached views of shared resources. Fence
// reads even when no cached listing has seen the shared item yet.
func (c *Cache) InvalidateRenameResources(storageID string, resources map[storage.RenameResource]struct{}) {
	ids := make(map[string]struct{}, len(resources))
	for resource := range resources {
		ids[resource.ID] = struct{}{}
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	c.advanceGenerationLocked(storageID)
	entries := c.store.entriesForStorage(storageID, c.now())
	for _, entry := range entries {
		for _, item := range entry.listing.Items {
			if _, match := ids[item.RenameResource.ID]; match {
				ids[item.ID] = struct{}{}
			}
		}
	}
	for _, entry := range entries {
		_, affected := ids[entry.directoryID]
		if !affected && entry.ancestry != nil {
			affected = slices.ContainsFunc(entry.ancestry.Chain, func(node storage.DirectoryAncestryNode) bool {
				_, match := ids[node.ID]
				return match
			})
		}
		if !affected {
			affected = slices.ContainsFunc(entry.listing.Items, func(item storage.FileItem) bool {
				_, match := ids[item.ID]
				_, parent := ids[item.RenameParent.ID]
				return match || parent
			})
		}
		if affected {
			c.store.deleteEntry(entry)
		}
	}
}

// InvalidateAll removes all cached listings across all connections and advances every
// known connection's generation so in-flight reads cannot repopulate invalidated state.
func (c *Cache) InvalidateAll() {
	c.mu.Lock()
	c.invalidateLocked("", c.now())
	for id := range c.generations {
		c.advanceGenerationLocked(id)
	}
	c.mu.Unlock()
	c.log(slog.LevelDebug, "Connection directory cache invalidated scope=all")
}

// InvalidateDirectory invalidates a directory (or the entire storage if it aliases root)
// and any cached descendants or known parent listing.
func (c *Cache) InvalidateDirectory(key DirectoryKey, parent *storage.Location) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.invalidateDirectoryLocked(key, parent, c.now())
}

func (c *Cache) invalidateDirectoryLocked(key DirectoryKey, parent *storage.Location, now time.Time) {
	resolvedKey, entry := c.findLocked(key, now, false)
	switch resolvedKey.Location.Kind {
	case storage.LocationRoot:
		c.invalidateLocked(resolvedKey.StorageID, now)
	case storage.LocationID:
		effectiveParent := parent
		if effectiveParent == nil && entry != nil {
			effectiveParent = entry.parent
		}
		snap := scopeSnapshot{
			folderIDs: map[string]struct{}{resolvedKey.Location.Value: {}},
		}
		if effectiveParent != nil {
			snap.staleParents = map[storage.Location]struct{}{*effectiveParent: {}}
		}
		c.applyRenameLocked(resolvedKey.StorageID, snap, nil, now)
	case storage.LocationPath:
		c.invalidatePathSubtreeLocked(resolvedKey, parent, entry, now)
	}
}

func (c *Cache) invalidatePathSubtreeLocked(
	key DirectoryKey,
	parent *storage.Location,
	entry *cacheEntry,
	now time.Time,
) {
	target := strings.Trim(key.Location.Value, "/")
	if target == "" {
		c.invalidateLocked(key.StorageID, now)
		return
	}
	prefix := target + "/"
	var effectiveParent storage.Location
	switch {
	case parent != nil:
		effectiveParent = *parent
	case entry != nil && entry.parent != nil:
		effectiveParent = *entry.parent
	default:
		effectiveParent = storage.RootLocation()
		if p := path.Dir(target); p != "." {
			effectiveParent = storage.PathLocation(p)
		}
	}
	for _, item := range c.store.entriesForStorage(key.StorageID, now) {
		isTargetOrParent := item.key.Location == key.Location || item.key.Location == effectiveParent
		isDescendant := item.key.Location.Kind == storage.LocationPath && strings.HasPrefix(item.key.Location.Value, prefix)
		if isTargetOrParent || isDescendant {
			c.store.deleteEntry(item)
		}
	}
}

// ReconcileRefresh compares a live refreshed listing's ancestry and child folders against
// cached snapshots, invalidating conflicting subtrees and stale parents.
// Returns true if any cached entries were invalidated.
func (c *Cache) ReconcileRefresh(key DirectoryKey, listing storage.DirectoryListing) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.reconcileRefreshLocked(key, listing, c.now())
}

func (c *Cache) reconcileRefreshLocked(key DirectoryKey, listing storage.DirectoryListing, now time.Time) bool {
	fresh := listingAncestry(listing)
	if fresh == nil {
		// Without a complete live chain, refresh cannot rule out moved ancestors.
		c.invalidateLocked(key.StorageID, now)
		return true
	}
	c.store.expire(now)
	folderIDs := make(map[string]struct{})
	staleParents := make(map[storage.Location]struct{})

	targetLoc := key.Location
	if listing.Location != nil {
		targetLoc = *listing.Location
	}
	if _, prev := c.findLocked(DirectoryKey{
		StorageID: key.StorageID,
		Revision:  key.Revision,
		Location:  targetLoc,
	}, now, false); prev != nil {
		currentItems := make(map[string]storage.FileItem, len(listing.Items))
		for _, item := range listing.Items {
			currentItems[item.ID] = item
		}
		for _, item := range prev.listing.Items {
			if !item.IsDirectory {
				continue
			}
			cur, ok := currentItems[item.ID]
			if !ok || !cur.IsDirectory || cur.Name != item.Name {
				folderIDs[item.ID] = struct{}{}
			}
		}
	}

	rootID := fresh.Chain[0].ID
	for index, node := range fresh.Chain {
		idxKey := ancestorIndexKey{
			StorageID: key.StorageID,
			Revision:  key.Revision,
			IsRoot:    index == 0,
		}
		if index > 0 {
			idxKey.FolderID = node.ID
		}
		refs := c.ancestors[idxKey]
		if len(refs) == 0 {
			continue
		}
		for ek := range refs {
			old := c.store.items[ek].ancestry
			if index == 0 {
				if old.Chain[0] != fresh.Chain[0] || !storage.EqualPtr(old.DriveID, fresh.DriveID) {
					c.invalidateLocked(key.StorageID, now)
					return true
				}
				continue
			}
			oldIndex := 0
			for i, oldNode := range old.Chain {
				if oldNode.ID == node.ID {
					oldIndex = i
					break
				}
			}
			oldParent := old.Chain[oldIndex-1].ID
			newParent := fresh.Chain[index-1].ID
			if old.Chain[oldIndex].Name != node.Name || oldParent != newParent {
				folderIDs[node.ID] = struct{}{}
				for _, pID := range []string{oldParent, newParent} {
					if pID == rootID {
						staleParents[storage.RootLocation()] = struct{}{}
					} else {
						staleParents[storage.IDLocation(pID)] = struct{}{}
					}
				}
			}
		}
	}

	if len(folderIDs) == 0 {
		return false
	}
	c.applyRenameLocked(key.StorageID, scopeSnapshot{
		folderIDs:    folderIDs,
		staleParents: staleParents,
	}, nil, now)
	return true
}

// FinishRename reconciles cached listings after a completed rename operation by
// patching unaffected parent listings at revision or invalidating impacted subtrees.
func (c *Cache) FinishRename(storageID string, revision int, scope *RenameCacheScope) {
	snap := scope.snapshot()
	c.mu.Lock()
	defer c.mu.Unlock()
	c.finishRenameLocked(storageID, revision, snap, c.now())
}

func (c *Cache) finishRenameLocked(storageID string, revision int, snap scopeSnapshot, now time.Time) {
	if snap.outcomeUnknown {
		c.invalidateLocked(storageID, now)
		return
	}
	if len(snap.updates) > 0 || len(snap.staleParents) > 0 {
		rev := revision
		c.applyRenameLocked(storageID, snap, &rev, now)
	}
}

// InvalidateRename invalidates affected subtrees and parent listings without patching.
func (c *Cache) InvalidateRename(storageID string, scope *RenameCacheScope) {
	snap := scope.snapshot()
	c.mu.Lock()
	defer c.mu.Unlock()
	c.applyRenameLocked(storageID, snap, nil, c.now())
}

func (c *Cache) applyRenameLocked(storageID string, snap scopeSnapshot, patchRevision *int, now time.Time) {
	updatesByParent := make(map[storage.Location]map[string]renameUpdate)
	addParentUpdate := func(parent storage.Location, fileID string, upd renameUpdate) {
		m := updatesByParent[parent]
		if m == nil {
			m = make(map[string]renameUpdate)
			updatesByParent[parent] = m
		}
		m[fileID] = upd
	}
	for fileID, upd := range snap.updates {
		addParentUpdate(upd.parent, fileID, upd)
		if upd.current.ParentLocation != nil {
			addParentUpdate(*upd.current.ParentLocation, fileID, upd)
		}
	}

	entries := c.store.entriesForStorage(storageID, now)
	revisions := make(map[int]struct{})
	for _, entry := range entries {
		revisions[entry.key.Revision] = struct{}{}
	}
	subtree := make(map[DirectoryKey]struct{})
	for rev := range revisions {
		for folderID := range snap.folderIDs {
			for k := range c.ancestors[ancestorIndexKey{
				StorageID: storageID,
				Revision:  rev,
				FolderID:  folderID,
			}] {
				subtree[k] = struct{}{}
			}
		}
	}

	type patchJob struct {
		entry   *cacheEntry
		updates map[string]renameUpdate
	}
	var patchable []patchJob

	for _, entry := range entries {
		key := entry.key
		locations := make([]storage.Location, 0, 2)
		locations = append(locations, key.Location)
		if entry.directoryID != "" {
			idLoc := storage.IDLocation(entry.directoryID)
			if idLoc != key.Location {
				locations = append(locations, idLoc)
			}
		}

		updates := make(map[string]renameUpdate)
		staleParentHit := false
		for _, loc := range locations {
			if _, hit := snap.staleParents[loc]; hit {
				staleParentHit = true
			}
			maps.Copy(updates, updatesByParent[loc])
		}

		_, inSubtree := subtree[key]
		// An unindexed listing cannot prove it lies outside a renamed subtree.
		unindexedWithFolders := len(snap.folderIDs) > 0 && entry.ancestry == nil
		revisionMismatch := len(updates) > 0 && (patchRevision == nil || key.Revision != *patchRevision)

		if inSubtree || unindexedWithFolders || staleParentHit || revisionMismatch {
			c.store.deleteEntry(entry)
		} else if len(updates) > 0 {
			patchable = append(patchable, patchJob{entry: entry, updates: updates})
		}
	}

	for _, job := range patchable {
		updated, ok := patchParent(job.entry, job.updates)
		if !ok {
			c.store.deleteEntry(job.entry)
		} else {
			c.storeLocked(updated, now)
		}
	}
}

func patchParent(entry *cacheEntry, updates map[string]renameUpdate) (*cacheEntry, bool) {
	listing := storage.CloneDirectoryListing(entry.listing)
	positions := make(map[string]int, len(listing.Items))
	for i, item := range listing.Items {
		positions[item.ID] = i
	}
	parentLocations := map[storage.Location]struct{}{
		entry.key.Location: {},
	}
	if entry.directoryID != "" {
		parentLocations[storage.IDLocation(entry.directoryID)] = struct{}{}
	}

	for fileID, upd := range updates {
		idx, ok := positions[fileID]
		if !ok {
			return nil, false
		}
		if _, ok := parentLocations[upd.parent]; !ok {
			return nil, false
		}
		cur := upd.current
		if cur.ParentLocation == nil {
			return nil, false
		}
		if _, ok := parentLocations[*cur.ParentLocation]; !ok {
			return nil, false
		}
		prev := listing.Items[idx]
		if prev.Name != upd.originalName || prev.IsDirectory != cur.IsDirectory {
			return nil, false
		}
		if cur.ParentPath != nil && *cur.ParentPath != prev.ParentPath {
			return nil, false
		}

		// Single rename can confirm identity without returning browse paths.
		parentPath := prev.ParentPath
		var newPath string
		switch {
		case cur.Path != nil:
			newPath = *cur.Path
		case parentPath == "":
			newPath = cur.Name
		case cur.Name == "":
			newPath = parentPath
		default:
			newPath = parentPath + "/" + cur.Name
		}

		resource := prev.RenameResource
		if cur.ID != prev.ID && resource.ID == prev.ID {
			resource.ID = cur.ID
		}

		listing.Items[idx] = storage.FileItem{
			RenameResource:  resource,
			RenameParent:    prev.RenameParent,
			ID:              cur.ID,
			Name:            cur.Name,
			Path:            newPath,
			ParentPath:      parentPath,
			IsDirectory:     cur.IsDirectory,
			Size:            storage.ClonePtr(cur.Size),
			ModifiedAt:      storage.ClonePtr(cur.ModifiedAt),
			Location:        storage.ClonePtr(cur.Location),
			ParentLocation:  storage.ClonePtr(cur.ParentLocation),
			CanRename:       storage.ClonePtr(cur.CanRename),
			CanListChildren: storage.ClonePtr(prev.CanListChildren),
			MimeType:        storage.ClonePtr(cur.MimeType),
		}
	}

	seenIDs := make(map[string]struct{}, len(listing.Items))
	for _, item := range listing.Items {
		if _, dup := seenIDs[item.ID]; dup {
			return nil, false
		}
		seenIDs[item.ID] = struct{}{}
	}

	return &cacheEntry{
		key:         entry.key,
		listing:     listing,
		expiresAt:   entry.expiresAt,
		directoryID: entry.directoryID,
		parent:      entry.parent,
		ancestry:    entry.ancestry,
		recordedAt:  entry.recordedAt,
		recordedSeq: entry.recordedSeq,
		heapIdx:     -1,
	}, true
}

func findChildFolder(parent storage.DirectoryListing, childID string) (storage.FileItem, bool) {
	for _, item := range parent.Items {
		if item.ID == childID && item.IsDirectory {
			return item, true
		}
	}
	return storage.FileItem{}, false
}

func getBreadcrumbs(listing storage.DirectoryListing) []storage.DirectoryBreadcrumb {
	chain := listing.Breadcrumbs
	if len(chain) == 0 || listing.Location == nil {
		return nil
	}
	if chain[0].Location.Kind != storage.LocationRoot || chain[len(chain)-1].Location != *listing.Location {
		return nil
	}
	return chain
}

func listingAncestry(listing storage.DirectoryListing) *storage.DirectoryAncestry {
	chain := getBreadcrumbs(listing)
	if len(chain) == 0 || listing.DirectoryID == nil || *listing.DirectoryID == "" {
		return nil
	}
	// Root's opaque ID is not carried in the public RootLocation breadcrumb.
	var rootID string
	if listing.Location.Kind == storage.LocationRoot {
		rootID = *listing.DirectoryID
	} else {
		rootID = listing.RootID
	}
	if rootID == "" {
		return nil
	}
	pairs := make([]storage.DirectoryAncestryNode, len(chain))
	pairs[0] = storage.DirectoryAncestryNode{ID: rootID, Name: chain[0].Name}
	seen := map[string]struct{}{rootID: {}}
	for i := 1; i < len(chain); i++ {
		loc := chain[i].Location
		if loc.Kind != storage.LocationID || loc.Value == "" {
			return nil
		}
		if _, dup := seen[loc.Value]; dup {
			return nil
		}
		seen[loc.Value] = struct{}{}
		pairs[i] = storage.DirectoryAncestryNode{ID: loc.Value, Name: chain[i].Name}
	}
	if pairs[len(pairs)-1].ID != *listing.DirectoryID {
		return nil
	}
	if len(pairs) == 1 {
		if listing.ParentLocation != nil {
			return nil
		}
	} else {
		expectedParent := storage.RootLocation()
		if len(pairs) > 2 {
			expectedParent = storage.IDLocation(pairs[len(pairs)-2].ID)
		}
		if listing.ParentLocation == nil || *listing.ParentLocation != expectedParent {
			return nil
		}
	}
	return &storage.DirectoryAncestry{
		Chain:   pairs,
		DriveID: storage.ClonePtr(listing.DriveID),
	}
}
