package historydb

import (
	"math"
	"sync"
	"time"
)

// base is the process-wide reference point for sample timestamps. Samples are
// stamped with monotonic seconds since base and only converted to wall-clock
// time when they are served, so an NTP step (or an operator setting the clock)
// cannot shift or reorder a series that has already been recorded.
var base = time.Now()

// monoNow returns the seconds elapsed on the monotonic clock since base.
func monoNow() float64 { return time.Since(base).Seconds() }

// Series is a fixed-size ring buffer of periodic samples: one slot per
// sampling interval covering the whole retention window, written in place and
// overwriting the oldest slot. Sizing the buffer to the retention makes
// expiry implicit — there is no sweep to run and no map to grow.
//
// A sample may also carry "no data" (see RecordGap), which is served as a JSON
// null so the chart breaks its line instead of drawing a zero that would read
// as "the link was up and idle".
type Series struct {
	mu sync.RWMutex
	// times holds each slot's monotonic timestamp; 0 means never written.
	times []float64
	// values holds each slot's value; NaN marks a no-data sample.
	values []float64
	// last is the index of the newest sample, -1 while the series is empty.
	last int
}

// NewSeries creates a series holding retention/interval samples. Both
// arguments must be positive; a buffer of at least one slot is always
// allocated.
func NewSeries(retention, interval time.Duration) *Series {
	slots := 1
	if interval > 0 && retention > interval {
		slots = int(retention / interval)
	}
	return &Series{
		times:  make([]float64, slots),
		values: make([]float64, slots),
		last:   -1,
	}
}

// Record stores one sample taken now.
func (s *Series) Record(value float64) { s.record(value) }

// RecordGap stores a sample that carries no usable data — the source was
// unavailable for the window, or its counter went backwards. It keeps the
// series' timeline honest: the point exists, its value is unknown.
func (s *Series) RecordGap() { s.record(math.NaN()) }

func (s *Series) record(value float64) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.last++
	if s.last >= len(s.values) {
		s.last = 0
	}
	s.times[s.last] = monoNow()
	s.values[s.last] = value
}

// Len returns the number of samples currently held.
func (s *Series) Len() int {
	s.mu.RLock()
	defer s.mu.RUnlock()

	n := 0
	for _, t := range s.times {
		if t > 0 {
			n++
		}
	}
	return n
}

// ToSlice returns every sample held, oldest first.
func (s *Series) ToSlice() [][2]any {
	return s.ToSliceRange(0, 0)
}

// ToSliceRange returns the samples whose wall-clock timestamp falls within
// [from, to], oldest first; a zero bound leaves that side of the range open.
// Each entry is [unix seconds, value], with a nil value for a no-data sample.
//
// The stored monotonic timestamps are converted to wall clock here, at read
// time, using the current offset between the two clocks — the same trick
// aprsc's counterdata module uses.
func (s *Series) ToSliceRange(from, to float64) [][2]any {
	s.mu.RLock()
	defer s.mu.RUnlock()

	ret := make([][2]any, 0, len(s.values))
	if s.last < 0 {
		return ret
	}

	// Offset between the monotonic sample clock and the wall clock right now.
	offset := float64(time.Now().UnixNano())/1e9 - monoNow()

	// Walk from the oldest slot (just after the newest) round to the newest.
	for i := s.last + 1; ; i++ {
		if i >= len(s.values) {
			i = 0
		}

		if t := s.times[i]; t > 0 {
			ts := t + offset
			if (from <= 0 || ts >= from) && (to <= 0 || ts <= to) {
				if v := s.values[i]; math.IsNaN(v) {
					ret = append(ret, [2]any{ts, nil})
				} else {
					ret = append(ret, [2]any{ts, v})
				}
			}
		}

		if i == s.last {
			break
		}
	}
	return ret
}
