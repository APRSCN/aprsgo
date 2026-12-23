package uplink

import (
	"sync/atomic"
	"time"

	"github.com/APRSCN/aprsgo/internal/metrics"
)

const (
	statsRetention = 72 * time.Hour
	// statsInterval is the sampling period of the history series.
	statsInterval = 1 * time.Minute
	// Longer sampling delays produce a gap instead of a stretched average.
	staleWindow = 2 * statsInterval
)

// counters aggregates traffic across all uplink groups for this process.
var counters = new(metrics.Counters)

// lastRX is shared by uplink receive handlers and status readers.
var lastRX atomic.Pointer[time.Time]

// SetLast records the time of the most recent packet received from the uplink.
func SetLast(t time.Time) { lastRX.Store(&t) }

// LastTime returns the time of the most recent packet received from the
// uplink (zero value if none yet).
func LastTime() time.Time {
	if p := lastRX.Load(); p != nil {
		return *p
	}
	return time.Time{}
}

// rate samples process and group counters once per second; Counters controls
// when an average is published, including its initial warmup window.
func rate() {
	defer mgrWG.Done()
	stop := currentStop() // capture locally; Reload re-arms the package var
	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			counters.UpdateRates()
			groupsMu.RLock()
			for _, g := range groups {
				g.counters.UpdateRates()
			}
			groupsMu.RUnlock()
		}
	}
}

var packetRXHistory = metrics.NewSeries(statsRetention, statsInterval)
var packetTXHistory = metrics.NewSeries(statsRetention, statsInterval)
var bytesRXHistory = metrics.NewSeries(statsRetention, statsInterval)
var bytesTXHistory = metrics.NewSeries(statsRetention, statsInterval)

// windowRate returns the average per-second rate over a window given the
// cumulative totals at both ends. ok is false when the counter went backwards
// (a reset or wrap), meaning the window carries no usable value.
func windowRate(cur, prev uint64, elapsed float64) (value float64, ok bool) {
	if cur < prev || elapsed <= 0 {
		return 0, false
	}
	return float64(cur-prev) / elapsed, true
}

// recordRate records an average or a gap for an unusable window.
func recordRate(s *metrics.Series, cur, prev uint64, elapsed float64, usable bool) {
	value, ok := windowRate(cur, prev, elapsed)
	if !usable || !ok {
		s.RecordGap()
		return
	}
	s.Record(value)
}

// Sampling state survives reload alongside the process counters. Stop joins
// stats before another worker starts, so only one worker owns these fields.
var (
	statsLast   metrics.Statistics
	statsLastAt time.Time
)

// stats records deltas over its own sampling windows. These can differ from
// the windows used by Counters.UpdateRates and the live status page.
func stats() {
	defer mgrWG.Done()
	stop := currentStop() // capture locally; Reload re-arms the package var
	ticker := time.NewTicker(statsInterval)
	defer ticker.Stop()

	// First start only: open the window here. A restart keeps the window it
	// inherited.
	if statsLastAt.IsZero() {
		statsLast = counters.Snapshot()
		statsLastAt = time.Now()
	}

	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			now := time.Now()

			snap := counters.Snapshot()
			elapsed := now.Sub(statsLastAt)

			// Connectivity is checked at the sampling instant, not throughout
			// the window. Partial outages can still appear as a measured value.
			usable := AnyUp() && elapsed <= staleWindow

			secs := elapsed.Seconds()
			recordRate(packetRXHistory, snap.ReceivedPackets, statsLast.ReceivedPackets, secs, usable)
			recordRate(bytesRXHistory, snap.ReceivedBytes, statsLast.ReceivedBytes, secs, usable)
			recordRate(packetTXHistory, snap.SentPackets, statsLast.SentPackets, secs, usable)
			recordRate(bytesTXHistory, snap.SentBytes, statsLast.SentBytes, secs, usable)

			statsLast = snap
			statsLastAt = now
		}
	}
}

// StatsSnapshot returns aggregate uplink counters for this process.
func StatsSnapshot() metrics.Statistics { return counters.Snapshot() }

// HistorySnapshot groups historical packet and byte rates by direction.
type HistorySnapshot struct {
	PacketRX, PacketTX, BytesRX, BytesTX [][2]any
}

// History returns uplink samples for the supplied time range.
func History(from, to float64) HistorySnapshot {
	return HistorySnapshot{
		PacketRX: packetRXHistory.ToSliceRange(from, to), PacketTX: packetTXHistory.ToSliceRange(from, to),
		BytesRX: bytesRXHistory.ToSliceRange(from, to), BytesTX: bytesTXHistory.ToSliceRange(from, to),
	}
}
