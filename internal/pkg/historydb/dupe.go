package historydb

import (
	"container/list"
	"errors"
	"strings"
	"sync"
	"time"
)

// ErrDupeCapacity rejects new packets when their keys cannot be retained.
var ErrDupeCapacity = errors.New("duplicate cache at capacity")

const maxDupeEntries = 350000

type dupeEntry struct {
	key string
	at  time.Time
}

// DupeChecker suppresses repeats for a window after the first accepted packet.
// It compares source, destination (without SSID), and information, ignoring
// routing paths. Stored corruption variants catch altered copies without
// normalising new input before comparison. All methods are concurrency-safe.
type DupeChecker struct {
	mu                sync.Mutex
	seen              map[string]*list.Element
	order             list.List
	window            time.Duration
	capacity          int
	rejected, expired uint64
	now               func() time.Time
}

// NewDupeChecker creates a cache for a positive suppression window.
func NewDupeChecker(window time.Duration) *DupeChecker {
	return NewDupeCheckerWithCapacity(window, maxDupeEntries)
}

// Capacity counts canonical keys and corruption variants together. Live keys
// are never evicted to admit a new packet; saturation returns ErrDupeCapacity.
func NewDupeCheckerWithCapacity(window time.Duration, capacity int) *DupeChecker {
	if window <= 0 || capacity < 1 {
		panic("duplicate cache requires positive retention and capacity")
	}
	return &DupeChecker{seen: make(map[string]*list.Element), window: window, capacity: capacity, now: time.Now}
}

// dupeKey combines the source, destination without its SSID and information field.
func dupeKey(packet string) string {
	head, info, ok := strings.Cut(packet, ":")
	if !ok {
		return packet
	}
	source, path, ok := strings.Cut(head, ">")
	if !ok {
		return packet
	}
	dest, _, _ := strings.Cut(path, ",")
	dest, _, _ = strings.Cut(dest, "-")
	return source + ">" + dest + ":" + info
}

// mangleVariants returns the set of normalised variants of key (excluding key
// itself) that lightly-corrupted copies might arrive as. Only variants that
// actually differ from key are returned.
func mangleVariants(key string) []string {
	special := false
	for i := range len(key) {
		if key[i] < 0x20 || key[i] >= 0x7f {
			special = true
			break
		}
	}
	if !special {
		if trimmed := strings.TrimRight(key, " "); trimmed != key {
			return []string{trimmed}
		}
		return nil
	}

	var out []string
	seen := map[string]struct{}{key: {}}
	add := func(s string) {
		if _, dup := seen[s]; dup {
			return
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}

	b := []byte(key)

	// Trailing spaces removed.
	add(strings.TrimRight(key, " "))

	// High-bit handling: strip 8-bit bytes / clear high bit / replace with space.
	var strip8, clear8, space8 []byte
	hasHigh := false
	for _, c := range b {
		if c&0x80 != 0 {
			hasHigh = true
			clear8 = append(clear8, c&0x7f)
			space8 = append(space8, ' ')
			// strip8: drop the byte entirely
		} else {
			strip8 = append(strip8, c)
			clear8 = append(clear8, c)
			space8 = append(space8, c)
		}
	}
	if hasHigh {
		add(string(strip8))
		add(string(clear8))
		add(string(space8))
	}

	// Low control bytes (0x01..0x1f): strip / replace with space.
	var lowStrip, lowSpace []byte
	hasLow := false
	for _, c := range b {
		if c < 0x20 && c > 0 {
			hasLow = true
			lowSpace = append(lowSpace, ' ')
			// lowStrip: drop
		} else {
			lowStrip = append(lowStrip, c)
			lowSpace = append(lowSpace, c)
		}
	}
	if hasLow {
		add(string(lowStrip))
		add(string(lowSpace))
	}

	// DEL bytes (0x7f): strip / replace with space.
	var delStrip, delSpace []byte
	hasDel := false
	for _, c := range b {
		if c == 0x7f {
			hasDel = true
			delSpace = append(delSpace, ' ')
			// delStrip: drop
		} else {
			delStrip = append(delStrip, c)
			delSpace = append(delSpace, c)
		}
	}
	if hasDel {
		add(string(delStrip))
		add(string(delSpace))
	}

	return out
}

// Seen reserves every required key atomically before the packet can be
// forwarded. Repeats do not extend their original suppression window.
func (d *DupeChecker) Seen(packet string) (bool, error) {
	key := dupeKey(packet)
	d.mu.Lock()
	defer d.mu.Unlock()
	now := d.now()
	d.pruneLocked(now)
	if d.seen[key] != nil {
		return true, nil
	}
	variants := mangleVariants(key)
	needed := 1
	for _, v := range variants {
		if d.seen[v] == nil {
			needed++
		}
	}
	if len(d.seen)+needed > d.capacity {
		d.rejected++
		return false, ErrDupeCapacity
	}
	d.storeLocked(key, now)
	for _, v := range variants {
		d.storeLocked(v, now)
	}
	return false, nil
}

func (d *DupeChecker) storeLocked(key string, now time.Time) {
	if e := d.seen[key]; e != nil {
		e.Value.(*dupeEntry).at = now
		d.order.MoveToBack(e)
		return
	}
	key = strings.Clone(key)
	d.seen[key] = d.order.PushBack(&dupeEntry{key, now})
}

// Cleanup removes expired keys without admitting a packet.
func (d *DupeChecker) Cleanup() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.pruneLocked(d.now())
}

func (d *DupeChecker) pruneLocked(now time.Time) {
	for e := d.order.Front(); e != nil && now.Sub(e.Value.(*dupeEntry).at) >= d.window; e = d.order.Front() {
		delete(d.seen, e.Value.(*dupeEntry).key)
		d.order.Remove(e)
		d.expired++
	}
}

// Stats returns key occupancy and cumulative expiry and rejection counts.
func (d *DupeChecker) Stats() CacheStats {
	d.mu.Lock()
	defer d.mu.Unlock()
	return CacheStats{Entries: len(d.seen), Capacity: d.capacity, Rejected: d.rejected, Expired: d.expired}
}
