package model

import (
	"sync"
	"testing"
	"time"
)

func TestCountersSnapshot(t *testing.T) {
	var c Counters
	c.AddSentPackets(3)
	c.AddReceivedPackets(5)
	c.AddReceivedDups(2)
	c.AddReceivedErrors(1)
	c.AddReceivedQDrop(4)
	c.AddSentBytes(100)
	c.AddReceivedBytes(200)

	s := c.Snapshot()
	if s.SentPackets != 3 || s.ReceivedPackets != 5 || s.ReceivedDups != 2 ||
		s.ReceivedErrors != 1 || s.ReceivedQDrop != 4 || s.SentBytes != 100 || s.ReceivedBytes != 200 {
		t.Errorf("snapshot mismatch: %+v", s)
	}
}

// approxRate reports whether got is within tolerance of want. Rates are
// derived from a real elapsed time that is a hair longer than the nominal
// window, so exact comparison would be flaky.
func approxRate(got, want, tolerance float64) bool {
	d := got - want
	if d < 0 {
		d = -d
	}
	return d <= tolerance
}

func TestCountersRates(t *testing.T) {
	var c Counters

	// The first call only opens the averaging window; there is no window to
	// average over yet, so no rate is published.
	c.AddReceivedPackets(10)
	c.UpdateRates()
	if s := c.Snapshot(); s.RecvPacketRate != 0 {
		t.Errorf("rate published before any window elapsed: %v", s.RecvPacketRate)
	}

	// A full window carrying 60 packets and 600 bytes averages to 1 packet/s
	// and 10 bytes/s.
	c.AddReceivedPackets(60)
	c.AddSentBytes(600)
	c.windowStart = time.Now().Add(-RateWindow)
	c.UpdateRates()
	if s := c.Snapshot(); !approxRate(s.RecvPacketRate, 1, 0.05) || !approxRate(s.SendByteRate, 10, 0.5) {
		t.Errorf("first window wrong: recv=%v sendBytes=%v, want ~1 and ~10", s.RecvPacketRate, s.SendByteRate)
	}

	// Inside a window nothing is recomputed: a burst cannot move the published
	// rate until the window closes.
	c.AddReceivedPackets(120)
	c.UpdateRates()
	if s := c.Snapshot(); !approxRate(s.RecvPacketRate, 1, 0.05) {
		t.Errorf("rate moved inside the window: recv=%v, want ~1", s.RecvPacketRate)
	}

	// Once the next window closes only its own delta counts.
	c.windowStart = time.Now().Add(-RateWindow)
	c.UpdateRates()
	if s := c.Snapshot(); !approxRate(s.RecvPacketRate, 2, 0.05) {
		t.Errorf("second window wrong: recv=%v, want ~2", s.RecvPacketRate)
	}
}

func TestCountersRateWarmup(t *testing.T) {
	var c Counters
	c.UpdateRates() // baseline
	c.AddReceivedPackets(30)

	// Windows shorter than the warm-up threshold publish nothing: they are
	// exactly the short-window jitter the averaging exists to remove.
	c.UpdateRates()
	if s := c.Snapshot(); s.RecvPacketRate != 0 {
		t.Errorf("rate published for a sub-warmup window: %v", s.RecvPacketRate)
	}

	// Past the threshold a partial window is published so a fresh counter
	// shows traffic, but it does not start a new window.
	c.windowStart = time.Now().Add(-30 * time.Second)
	c.UpdateRates()
	if s := c.Snapshot(); !approxRate(s.RecvPacketRate, 1, 0.05) {
		t.Errorf("warm-up rate = %v, want ~1 (30 packets over 30s)", s.RecvPacketRate)
	}
	if c.warmedUp {
		t.Error("a partial window must not mark the counter warmed up")
	}

	// When the full window finally closes, the same traffic is averaged over
	// the whole minute.
	c.windowStart = time.Now().Add(-RateWindow)
	c.UpdateRates()
	if s := c.Snapshot(); !approxRate(s.RecvPacketRate, 0.5, 0.05) {
		t.Errorf("closed window rate = %v, want ~0.5 (30 packets over 60s)", s.RecvPacketRate)
	}
	if !c.warmedUp {
		t.Error("a closed window must mark the counter warmed up")
	}
}

// TestCountersConcurrent exercises concurrent atomic increments; run with -race.
// (UpdateRates is documented as single-goroutine, so it is only called after the
// concurrent writers finish.)
func TestCountersConcurrent(t *testing.T) {
	var c Counters
	const goroutines = 50
	const each = 1000

	var wg sync.WaitGroup
	wg.Add(goroutines)
	for i := 0; i < goroutines; i++ {
		go func() {
			defer wg.Done()
			for j := 0; j < each; j++ {
				c.AddReceivedPackets(1)
				c.AddReceivedBytes(2)
			}
		}()
	}
	wg.Wait()

	c.UpdateRates()
	s := c.Snapshot()
	if want := uint64(goroutines * each); s.ReceivedPackets != want {
		t.Errorf("ReceivedPackets = %d, want %d", s.ReceivedPackets, want)
	}
	if want := uint64(goroutines * each * 2); s.ReceivedBytes != want {
		t.Errorf("ReceivedBytes = %d, want %d", s.ReceivedBytes, want)
	}
}
