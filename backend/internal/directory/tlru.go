package directory

import (
	"container/heap"
	"container/list"
	"time"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/storage"
)

type cacheEntry struct {
	key         DirectoryKey
	listing     storage.DirectoryListing
	expiresAt   time.Time
	directoryID string
	parent      *storage.Location
	ancestry    *storage.DirectoryAncestry
	recordedAt  time.Time
	recordedSeq uint64

	lruElem *list.Element
	heapIdx int
}

// expiryHeap orders cached listings by earliest expiration deadline so
// active expiration only touches expired items without scanning live entries.
type expiryHeap []*cacheEntry

func (h expiryHeap) Len() int { return len(h) }

func (h expiryHeap) Less(i, j int) bool {
	if !h[i].expiresAt.Equal(h[j].expiresAt) {
		return h[i].expiresAt.Before(h[j].expiresAt)
	}
	return h[i].recordedSeq < h[j].recordedSeq
}

func (h expiryHeap) Swap(i, j int) {
	h[i], h[j] = h[j], h[i]
	h[i].heapIdx = i
	h[j].heapIdx = j
}

func (h *expiryHeap) Push(x any) {
	entry := x.(*cacheEntry)
	entry.heapIdx = len(*h)
	*h = append(*h, entry)
}

func (h *expiryHeap) Pop() any {
	old := *h
	n := len(old)
	entry := old[n-1]
	old[n-1] = nil
	entry.heapIdx = -1
	*h = old[:n-1]
	return entry
}

// tlruStore implements a synchronous Time-aware Least Recently Used (TLRU)
// cache with per-entry expiration deadlines, lazy+active expiration before
// capacity eviction, and an onRemove hook to keep derived indexes consistent.
type tlruStore struct {
	maxEntries int
	items      map[DirectoryKey]*cacheEntry
	lru        *list.List
	exp        expiryHeap
	onRemove   func(entry *cacheEntry)
}

func newTLRUStore(maxEntries int, onRemove func(entry *cacheEntry)) *tlruStore {
	return &tlruStore{
		maxEntries: maxEntries,
		items:      make(map[DirectoryKey]*cacheEntry),
		lru:        list.New(),
		onRemove:   onRemove,
	}
}

func (s *tlruStore) expire(now time.Time) {
	for len(s.exp) > 0 && !s.exp[0].expiresAt.After(now) {
		s.deleteEntry(s.exp[0])
	}
}

func (s *tlruStore) deleteEntry(entry *cacheEntry) {
	delete(s.items, entry.key)
	if entry.lruElem != nil {
		s.lru.Remove(entry.lruElem)
		entry.lruElem = nil
	}
	if entry.heapIdx >= 0 {
		heap.Remove(&s.exp, entry.heapIdx)
	}
	if s.onRemove != nil {
		s.onRemove(entry)
	}
}

func (s *tlruStore) touch(entry *cacheEntry) {
	if entry != nil && entry.lruElem != nil {
		s.lru.MoveToFront(entry.lruElem)
	}
}

func (s *tlruStore) lookup(key DirectoryKey, touchLRU bool) *cacheEntry {
	entry, ok := s.items[key]
	if !ok {
		return nil
	}
	if touchLRU {
		s.touch(entry)
	}
	return entry
}

func (s *tlruStore) put(entry *cacheEntry, now time.Time) bool {
	s.expire(now)
	if existing, ok := s.items[entry.key]; ok {
		s.deleteEntry(existing)
	}
	// Never insert an already-expired entry (e.g. a patch must never extend deadline).
	if !entry.expiresAt.After(now) {
		return false
	}
	for s.maxEntries > 0 && len(s.items) >= s.maxEntries {
		oldest := s.lru.Back()
		if oldest == nil {
			break
		}
		s.deleteEntry(oldest.Value.(*cacheEntry))
	}
	entry.lruElem = s.lru.PushFront(entry)
	heap.Push(&s.exp, entry)
	s.items[entry.key] = entry
	return true
}

func (s *tlruStore) entriesForStorage(storageID string, now time.Time) []*cacheEntry {
	s.expire(now)
	out := make([]*cacheEntry, 0, len(s.items))
	for _, entry := range s.items {
		if storageID == "" || entry.key.StorageID == storageID {
			out = append(out, entry)
		}
	}
	return out
}
