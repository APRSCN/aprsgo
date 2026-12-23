package historydb

import "time"

const (
	defaultHeardTTL = 30 * time.Minute
	maxHeard        = 4096
)

// HeardList is a bounded, expiring set of case-insensitive callsigns. Refresh
// order determines eviction; lookups never refresh it. All methods are safe
// for concurrent use. Take consumes one courtesy reservation.
type HeardList struct{ cache *stationCache[struct{}] }

// NewHeardList creates a bounded station cache with the default retention.
func NewHeardList() *HeardList { return NewHeardListTTL(defaultHeardTTL) }

// NewHeardListTTL selects the retention period, using the default for
// non-positive values.
func NewHeardListTTL(ttl time.Duration) *HeardList {
	return NewHeardListWithCapacity(ttl, maxHeard)
}

// NewHeardListWithCapacity sets a positive station limit and a retention
// period.
func NewHeardListWithCapacity(ttl time.Duration, capacity int) *HeardList {
	if ttl <= 0 {
		ttl = defaultHeardTTL
	}
	return &HeardList{cache: newStationCache[struct{}](capacity, ttl)}
}

// Add records or refreshes a station after normalising its callsign.
func (h *HeardList) Add(call string) { h.cache.set(call, struct{}{}) }

// Heard tests for an unexpired station without refreshing its timestamp.
func (h *HeardList) Heard(call string) bool { _, ok := h.cache.get(call); return ok }

// Take consumes one unexpired entry and reports whether it was present.
func (h *HeardList) Take(call string) bool { return h.cache.take(call) }

// Len reports stored entries including those awaiting expiry.
func (h *HeardList) Len() int { return h.cache.stats().Entries }

// Stats returns station occupancy and capacity counters.
func (h *HeardList) Stats() CacheStats { return h.cache.stats() }

// Cleanup removes expired entries.
func (h *HeardList) Cleanup() { h.cache.cleanup() }
