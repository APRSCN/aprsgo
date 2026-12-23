package historydb

import (
	"math"
	"time"
)

// Station records one cache entry at its original update time. Latitude
// and longitude are only set for the position history
type Station struct {
	Call    string    `json:"call"`
	Updated time.Time `json:"updated"`
	Lat     float64   `json:"lat,omitempty"`
	Lon     float64   `json:"lon,omitempty"`
}

func (c *stationCache[V]) exportLocked(convert func(V) coordinates) []Station {
	now := c.now()
	stations := make([]Station, 0, len(c.entries))
	for e := c.order.Front(); e != nil; e = e.Next() {
		v := e.Value.(*stationEntry[V])
		if now.Sub(v.at) >= c.ttl {
			continue
		}
		point := convert(v.value)
		stations = append(stations, Station{Call: v.key, Updated: v.at, Lat: point.lat, Lon: point.lon})
	}
	return stations
}

func (c *stationCache[V]) restoreLocked(entries []Station, convert func(Station) V) {
	now := c.now()
	var newer time.Time
	for i := len(entries) - 1; i >= 0 && len(c.entries) < c.capacity; i-- {
		e := entries[i]
		key := normalise(e.Call)
		if key == "" || c.entries[key] != nil || e.Updated.After(now) || now.Sub(e.Updated) >= c.ttl ||
			!newer.IsZero() && e.Updated.After(newer) || math.Abs(e.Lat) > 90 || math.Abs(e.Lon) > 180 ||
			math.IsNaN(e.Lat) || math.IsNaN(e.Lon) {
			continue
		}
		c.entries[key] = c.order.PushFront(&stationEntry[V]{key: key, value: convert(e), at: e.Updated})
		newer = e.Updated
	}
}

// Snapshot returns heard stations oldest first, without extending retention
func (h *HeardList) Snapshot() []Station {
	h.cache.mu.RLock()
	defer h.cache.mu.RUnlock()
	return h.cache.exportLocked(func(struct{}) coordinates { return coordinates{} })
}

// Restore loads unexpired stations without replacing newer observations
func (h *HeardList) Restore(s []Station) {
	h.cache.mu.Lock()
	defer h.cache.mu.Unlock()
	h.cache.restoreLocked(s, func(Station) struct{} { return struct{}{} })
}

// Snapshot returns positions oldest first and the retention pressure state
func (h *PositionHistory) Snapshot() ([]Station, bool) {
	h.cache.mu.RLock()
	defer h.cache.mu.RUnlock()
	return h.cache.exportLocked(func(v coordinates) coordinates { return v }), h.pressure
}

// Restore preserves the shorter lifetime across a restart, including when
// occupancy is between the entry and exit thresholds
func (h *PositionHistory) Restore(s []Station, pressure bool) {
	c := h.cache
	c.mu.Lock()
	defer c.mu.Unlock()
	h.pressure = h.pressure || pressure
	c.restoreLocked(s, func(v Station) coordinates { return coordinates{lat: v.Lat, lon: v.Lon} })
	h.adjustLocked(c.now())
}
