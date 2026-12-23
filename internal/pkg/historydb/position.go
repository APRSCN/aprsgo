package historydb

import (
	"math"
	"time"
)

const (
	posTTL = 48 * time.Hour
	// Oldest updated positions are evicted at this hard bound.
	maxPositions = 250000
)

type coordinates struct{ lat, lon float64 }

// PositionHistory holds bounded, expiring last-known station/object positions.
// Get does not extend retention. Methods are safe for concurrent use.
type PositionHistory struct {
	cache *stationCache[coordinates]
	// Both fields share the cache lock so a lookup can never observe an
	// extended lifetime before all previously expired entries are removed
	configured time.Duration
	pressure   bool
}

// NewPositionHistory creates an empty bounded position cache.
func NewPositionHistory() *PositionHistory {
	return &PositionHistory{cache: newStationCache[coordinates](maxPositions, posTTL), configured: posTTL}
}

// Positions is shared by accepted input and position-aware filters.
var Positions = NewPositionHistory()

// Update records valid coordinates, ignoring empty identifiers and invalid
// locations.
func (h *PositionHistory) Update(call string, lat, lon float64) {
	if math.IsNaN(lat) || math.IsNaN(lon) || lat < -90 || lat > 90 || lon < -180 || lon > 180 {
		return
	}
	c := h.cache
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	c.setLocked(call, coordinates{lat, lon}, now)
	h.adjustLocked(now)
}

// Get returns the last unexpired position without extending its lifetime.
func (h *PositionHistory) Get(call string) (lat, lon float64, ok bool) {
	p, ok := h.cache.get(call)
	return p.lat, p.lon, ok
}

// Len includes expired entries awaiting cleanup or the next update.
func (h *PositionHistory) Len() int { return h.cache.stats().Entries }

// Stats returns position capacity, occupancy and eviction counts.
func (h *PositionHistory) Stats() CacheStats { return h.cache.stats() }

// Cleanup releases expired position entries.
func (h *PositionHistory) Cleanup() {
	c := h.cache
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	c.cleanupLocked(now)
	h.adjustLocked(now)
}

// Retention returns the current lifetime since the last position update.
func (h *PositionHistory) Retention() time.Duration {
	h.cache.mu.RLock()
	defer h.cache.mu.RUnlock()
	return h.cache.ttl
}

// SetRetention applies a new lifetime, or the default for a zero duration.
// Discard expired entries before increasing retention to avoid reviving them.
func (h *PositionHistory) SetRetention(ttl time.Duration) {
	if ttl <= 0 {
		ttl = posTTL
	}
	c := h.cache
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	c.cleanupLocked(now)
	h.configured = ttl
	h.adjustLocked(now)
}

// Expire old positions faster at 90% occupancy.
// Keep the shorter lifetime until the cache has drained to 80%. The hard
// entry limit still bounds memory if all positions are younger than an hour
func (h *PositionHistory) adjustLocked(now time.Time) {
	c := h.cache
	if len(c.entries)*10 >= c.capacity*9 {
		h.pressure = true
	}
	next := h.configured
	if h.pressure {
		next = min(next, time.Hour)
	}
	if c.ttl != next {
		c.ttl = next
		c.cleanupLocked(now)
	}
	if h.pressure && len(c.entries)*10 <= c.capacity*8 {
		h.pressure = false
		c.ttl = h.configured
	}
}
