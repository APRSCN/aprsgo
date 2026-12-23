package historydb

import (
	"container/list"
	"strings"
	"sync"
	"time"
)

// CacheStats distinguishes pressure eviction/rejection from normal expiration.
type CacheStats struct {
	Entries   int           `json:"entries"`
	Retention time.Duration `json:"-"`
	Capacity  int           `json:"capacity"`
	Evicted   uint64        `json:"evicted"`
	Expired   uint64        `json:"expired"`
	Rejected  uint64        `json:"rejected"`
}

type stationEntry[V any] struct {
	key   string
	value V
	at    time.Time
}

// stationCache orders entries by last update, not last lookup. Expiration and
// eviction remove the front without scanning the whole station map.
type stationCache[V any] struct {
	mu       sync.RWMutex
	entries  map[string]*list.Element
	order    list.List
	capacity int
	ttl      time.Duration
	now      func() time.Time
	evicted  uint64
	expired  uint64
}

func newStationCache[V any](capacity int, ttl time.Duration) *stationCache[V] {
	if capacity < 1 || ttl <= 0 {
		panic("station cache requires positive capacity and retention")
	}
	return &stationCache[V]{entries: make(map[string]*list.Element), capacity: capacity, ttl: ttl, now: time.Now}
}

func normalise(call string) string { return strings.ToUpper(strings.TrimSpace(call)) }

func (c *stationCache[V]) set(key string, value V) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.setLocked(key, value, c.now())
}

func (c *stationCache[V]) setLocked(key string, value V, now time.Time) {
	key = normalise(key)
	if key == "" {
		return
	}
	c.cleanupLocked(now)
	if e := c.entries[key]; e != nil {
		entry := e.Value.(*stationEntry[V])
		entry.value, entry.at = value, now
		c.order.MoveToBack(e)
		return
	}
	if len(c.entries) == c.capacity {
		c.removeLocked(c.order.Front())
		c.evicted++
	}
	// Header substrings must not retain the packet's entire backing string.
	key = strings.Clone(key)
	c.entries[key] = c.order.PushBack(&stationEntry[V]{key: key, value: value, at: now})
}

func (c *stationCache[V]) get(key string) (V, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	var zero V
	// Receive-only clients often have no heard or courtesy entries at all
	if len(c.entries) == 0 {
		return zero, false
	}
	e := c.entries[normalise(key)]
	if e == nil {
		return zero, false
	}
	entry := e.Value.(*stationEntry[V])
	if c.now().Sub(entry.at) >= c.ttl {
		return zero, false
	}
	return entry.value, true
}

func (c *stationCache[V]) take(key string) bool {
	key = normalise(key)
	c.mu.Lock()
	defer c.mu.Unlock()
	e := c.entries[key]
	if e == nil {
		return false
	}
	valid := c.now().Sub(e.Value.(*stationEntry[V]).at) < c.ttl
	c.removeLocked(e)
	if !valid {
		c.expired++
	}
	return valid
}

func (c *stationCache[V]) removeLocked(e *list.Element) {
	delete(c.entries, e.Value.(*stationEntry[V]).key)
	c.order.Remove(e)
}

func (c *stationCache[V]) cleanupLocked(now time.Time) {
	for e := c.order.Front(); e != nil && now.Sub(e.Value.(*stationEntry[V]).at) >= c.ttl; e = c.order.Front() {
		c.removeLocked(e)
		c.expired++
	}
}

func (c *stationCache[V]) cleanup() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cleanupLocked(c.now())
}

func (c *stationCache[V]) stats() CacheStats {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return CacheStats{Entries: len(c.entries), Capacity: c.capacity, Retention: c.ttl, Evicted: c.evicted, Expired: c.expired}
}
