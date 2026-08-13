package uplink

import (
	"testing"
	"time"

	"github.com/APRSCN/aprsgo/internal/pkg/historydb"
)

// newTestSeries returns a small series to record single samples into.
func newTestSeries() *historydb.Series {
	return historydb.NewSeries(time.Hour, statsInterval)
}

func TestWindowRate(t *testing.T) {
	tests := []struct {
		name      string
		cur, prev uint64
		elapsed   float64
		want      float64
		wantOK    bool
	}{
		{"full minute window", 6000, 0, 60, 100, true},
		{"partial window", 150, 100, 20, 2.5, true},
		{"late tick", 180, 0, 90, 2, true},
		{"no traffic is a measured zero", 500, 500, 60, 0, true},
		{"counter went backwards", 10, 20, 60, 0, false},
		{"zero elapsed", 100, 0, 0, 0, false},
		{"negative elapsed", 100, 0, -1, 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := windowRate(tt.cur, tt.prev, tt.elapsed)
			if got != tt.want || ok != tt.wantOK {
				t.Fatalf("windowRate(%d, %d, %v) = (%v, %v), want (%v, %v)",
					tt.cur, tt.prev, tt.elapsed, got, ok, tt.want, tt.wantOK)
			}
		})
	}
}

// A window the sampler could not measure must land in the series as a gap, not
// as a zero: "the uplink was down" and "the uplink was idle" have to look
// different on the chart.
func TestRecordRateGaps(t *testing.T) {
	tests := []struct {
		name      string
		cur, prev uint64
		elapsed   float64
		usable    bool
		wantGap   bool
	}{
		{"measured traffic", 600, 0, 60, true, false},
		{"measured zero", 600, 600, 60, true, false},
		{"link was down", 600, 600, 60, false, true},
		{"counter reset", 5, 600, 60, true, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newTestSeries()
			recordRate(s, tt.cur, tt.prev, tt.elapsed, tt.usable)

			got := s.ToSlice()
			if len(got) != 1 {
				t.Fatalf("len = %d, want 1 sample", len(got))
			}
			if gap := got[0][1] == nil; gap != tt.wantGap {
				t.Fatalf("sample = %#v, wantGap = %v", got[0][1], tt.wantGap)
			}
		})
	}
}
