package historydb

import (
	"sort"
	"sync"
	"time"
)

// MapFloat64History is the basic struct to record history with float64 map
type MapFloat64History struct {
	l *sync.RWMutex
	D map[any]float64
}

// NewMapFloat64History creates a new history map with float64
func NewMapFloat64History() *MapFloat64History {
	return &MapFloat64History{
		l: new(sync.RWMutex),
		D: make(map[any]float64),
	}
}

// Record records data
func (d *MapFloat64History) Record(key any, value float64) {
	d.l.Lock()
	defer d.l.Unlock()
	d.D[key] = value
}

// ClearByKey clears expired data by key as time
func (d *MapFloat64History) ClearByKey(TTL float64) {
	d.l.Lock()
	defer d.l.Unlock()
	// Get time now
	now := time.Now()

	for k := range d.D {
		if k.(float64)+TTL <= float64(now.UnixNano())/1e9 {
			delete(d.D, k)
		}
	}
}

// ToSlice transfers map to slice
func (d *MapFloat64History) ToSlice() [][2]any {
	return d.ToSliceRange(0, 0)
}

// ToSliceRange transfers map to a timestamp-sorted slice. When from or to is
// zero, that side of the range is left open.
func (d *MapFloat64History) ToSliceRange(from, to float64) [][2]any {
	d.l.RLock()
	defer d.l.RUnlock()

	ret := make([][2]any, 0, len(d.D))
	for k, v := range d.D {
		ts, ok := k.(float64)
		if !ok {
			continue
		}
		if from > 0 && ts < from {
			continue
		}
		if to > 0 && ts > to {
			continue
		}
		ret = append(ret, [2]any{ts, v})
	}
	sort.Slice(ret, func(i, j int) bool {
		return ret[i][0].(float64) < ret[j][0].(float64)
	})
	return ret
}
