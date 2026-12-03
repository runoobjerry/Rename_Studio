package rename

import (
	"crypto/rand"
	"encoding/hex"
	"maps"
	"sync"
	"time"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/storage"
)

const defaultPreviewTTL = 10 * time.Minute

// PreviewSnapshot holds an immutable preview calculation bound to a connection revision.
type PreviewSnapshot struct {
	PreviewID          string
	ExpiresAt          time.Time
	Request            PreviewRequest
	Response           PreviewResponse
	Sources            []storage.FileItem
	ConnectionRevision int
}

func cloneSnapshot(s PreviewSnapshot) PreviewSnapshot {
	return PreviewSnapshot{
		PreviewID:          s.PreviewID,
		ExpiresAt:          s.ExpiresAt,
		Request:            clonePreviewRequest(s.Request),
		Response:           clonePreviewResponse(s.Response),
		Sources:            cloneFileItems(s.Sources),
		ConnectionRevision: s.ConnectionRevision,
	}
}

// StoreOptions configures optional PreviewStore behavior.
type StoreOptions struct {
	TTL    *time.Duration
	Now    func() time.Time
	NextID func() string
}

// PreviewStore holds in-memory preview snapshots with TTL expiry and an epoch
// counter that prevents pre-reset concurrent previews from being published after
// a factory reset clears the store.
type PreviewStore struct {
	mu        sync.Mutex
	ttl       time.Duration
	nowFn     func() time.Time
	nextIDFn  func() string
	epoch     uint64
	snapshots map[string]PreviewSnapshot
}

// NewPreviewStore constructs a PreviewStore with a 10-minute default TTL.
func NewPreviewStore(opts StoreOptions) *PreviewStore {
	ttl := defaultPreviewTTL
	if opts.TTL != nil {
		ttl = *opts.TTL
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	nextIDFn := opts.NextID
	if nextIDFn == nil {
		nextIDFn = newUUIDv4
	}
	return &PreviewStore{
		ttl:       ttl,
		nowFn:     nowFn,
		nextIDFn:  nextIDFn,
		snapshots: make(map[string]PreviewSnapshot),
	}
}

// Epoch returns the store's current reset epoch so callers can fence concurrent
// preview publication against FactoryReset.
func (s *PreviewStore) Epoch() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.epoch
}

// Save stores a new snapshot and returns an independent copy of the PreviewResponse.
func (s *PreviewStore) Save(
	req PreviewRequest,
	items []PreviewItem,
	valid bool,
	sources []storage.FileItem,
	connectionRevision int,
) PreviewResponse {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.saveLocked(req, items, valid, sources, connectionRevision, nil)
}

// SaveIfEpoch atomically checks that the store's reset epoch has not changed,
// stores the new snapshot, and releases previousPreviewID for the same storage.
// Returns (response, false) if Clear was called since expectedEpoch was read.
func (s *PreviewStore) SaveIfEpoch(
	expectedEpoch uint64,
	req PreviewRequest,
	items []PreviewItem,
	valid bool,
	sources []storage.FileItem,
	connectionRevision int,
	previousPreviewID *string,
) (PreviewResponse, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.epoch != expectedEpoch {
		return PreviewResponse{}, false
	}
	return s.saveLocked(req, items, valid, sources, connectionRevision, previousPreviewID), true
}

func (s *PreviewStore) saveLocked(
	req PreviewRequest,
	items []PreviewItem,
	valid bool,
	sources []storage.FileItem,
	connectionRevision int,
	previousPreviewID *string,
) PreviewResponse {
	now := s.nowFn().UTC()
	s.purgeExpiredLocked(now)
	previewID := s.nextIDFn()
	resp := PreviewResponse{
		PreviewID: previewID,
		ExpiresAt: now.Add(s.ttl).UTC(),
		Items:     clonePreviewItems(items),
		Valid:     valid,
	}
	s.snapshots[previewID] = PreviewSnapshot{
		PreviewID:          previewID,
		ExpiresAt:          resp.ExpiresAt,
		Request:            clonePreviewRequest(req),
		Response:           clonePreviewResponse(resp),
		Sources:            cloneFileItems(sources),
		ConnectionRevision: connectionRevision,
	}
	// Only release the superseded snapshot after the new snapshot is stored;
	// replacement IDs are never part of the execution snapshot.
	if previousPreviewID != nil {
		s.releaseLocked(*previousPreviewID, req.StorageID)
	}
	return resp
}

// Get returns a deep copy of an active snapshot, or PreviewNotFound / PreviewExpired.
func (s *PreviewStore) Get(previewID string) (PreviewSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	snapshot, ok := s.snapshots[previewID]
	if !ok {
		return PreviewSnapshot{}, &fault.Error{
			Code:    fault.PreviewNotFound,
			Message: "Rename preview was not found",
		}
	}
	now := s.nowFn().UTC()
	if !snapshot.ExpiresAt.After(now) {
		delete(s.snapshots, previewID)
		return PreviewSnapshot{}, &fault.Error{
			Code:    fault.PreviewExpired,
			Message: "Rename preview has expired",
		}
	}
	return cloneSnapshot(snapshot), nil
}

// Consume removes a snapshot once pre-write revalidation has passed.
func (s *PreviewStore) Consume(previewID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.snapshots, previewID)
}

// Clear removes all snapshots and advances the reset epoch so concurrent
// pre-reset previews cannot publish stale snapshots afterward.
func (s *PreviewStore) Clear() {
	s.mu.Lock()
	defer s.mu.Unlock()
	clear(s.snapshots)
	s.epoch++
}

// Release removes previewID only if it belongs to storageID. Releasing a missing,
// expired, consumed, or cross-storage preview is a no-op.
func (s *PreviewStore) Release(previewID, storageID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.releaseLocked(previewID, storageID)
}

func (s *PreviewStore) releaseLocked(previewID, storageID string) {
	if snapshot, ok := s.snapshots[previewID]; ok && snapshot.Request.StorageID == storageID {
		delete(s.snapshots, previewID)
	}
}

// PurgeExpired removes all snapshots whose ExpiresAt is at or before the current time.
func (s *PreviewStore) PurgeExpired() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.purgeExpiredLocked(s.nowFn().UTC())
}

func (s *PreviewStore) purgeExpiredLocked(now time.Time) {
	maps.DeleteFunc(s.snapshots, func(_ string, snapshot PreviewSnapshot) bool {
		return !snapshot.ExpiresAt.After(now)
	})
}

func newUUIDv4() string {
	var b [16]byte
	rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	s := hex.EncodeToString(b[:])
	return s[:8] + "-" + s[8:12] + "-" + s[12:16] + "-" + s[16:20] + "-" + s[20:]
}
