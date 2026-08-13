package historydb

import (
	"math"
	"testing"
	"time"
)

func TestSeriesOrderAndWrap(t *testing.T) {
	// Four slots: retention 4x the interval.
	s := NewSeries(4*time.Minute, time.Minute)
	if got := len(s.values); got != 4 {
		t.Fatalf("slots = %d, want 4", got)
	}

	for i := 1; i <= 6; i++ {
		s.Record(float64(i))
	}

	got := s.ToSlice()
	if len(got) != 4 {
		t.Fatalf("len = %d, want 4 (ring must drop the oldest two)", len(got))
	}
	// Oldest first: the two earliest samples have been overwritten.
	for i, want := range []float64{3, 4, 5, 6} {
		if got[i][1] != want {
			t.Fatalf("sample %d = %v, want %v", i, got[i][1], want)
		}
	}
	// Timestamps must be non-decreasing.
	for i := 1; i < len(got); i++ {
		if got[i][0].(float64) < got[i-1][0].(float64) {
			t.Fatalf("timestamps out of order at %d: %v", i, got)
		}
	}
}

func TestSeriesEmpty(t *testing.T) {
	s := NewSeries(time.Hour, time.Minute)
	if got := s.ToSlice(); len(got) != 0 {
		t.Fatalf("empty series returned %d samples", len(got))
	}
	if got := s.Len(); got != 0 {
		t.Fatalf("Len = %d, want 0", got)
	}
}

func TestSeriesGapIsNil(t *testing.T) {
	s := NewSeries(time.Hour, time.Minute)
	s.Record(1.5)
	s.RecordGap()
	s.Record(2.5)

	got := s.ToSlice()
	if len(got) != 3 {
		t.Fatalf("len = %d, want 3", len(got))
	}
	if got[1][1] != nil {
		t.Fatalf("gap value = %#v, want nil (JSON null)", got[1][1])
	}
	if got[0][1] != 1.5 || got[2][1] != 2.5 {
		t.Fatalf("values around the gap = %v / %v", got[0][1], got[2][1])
	}
	// A gap still occupies a slot on the timeline.
	if got := s.Len(); got != 3 {
		t.Fatalf("Len = %d, want 3", got)
	}
}

func TestSeriesRangeFilter(t *testing.T) {
	s := NewSeries(time.Hour, time.Minute)
	s.Record(1)
	s.Record(2)

	now := float64(time.Now().UnixNano()) / 1e9

	// Both samples were just recorded, so a window ending in the far past and
	// one starting in the far future must both come back empty.
	if got := s.ToSliceRange(0, now-3600); len(got) != 0 {
		t.Fatalf("past window returned %d samples", len(got))
	}
	if got := s.ToSliceRange(now+3600, 0); len(got) != 0 {
		t.Fatalf("future window returned %d samples", len(got))
	}
	if got := s.ToSliceRange(now-3600, now+3600); len(got) != 2 {
		t.Fatalf("surrounding window returned %d samples, want 2", len(got))
	}
}

func TestSeriesTimestampsAreWallClock(t *testing.T) {
	s := NewSeries(time.Hour, time.Minute)
	s.Record(42)

	got := s.ToSlice()
	if len(got) != 1 {
		t.Fatalf("len = %d, want 1", len(got))
	}
	ts := got[0][0].(float64)
	now := float64(time.Now().UnixNano()) / 1e9
	if math.Abs(now-ts) > 5 {
		t.Fatalf("timestamp %v is not within 5s of now (%v)", ts, now)
	}
}
