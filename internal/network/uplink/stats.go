package uplink

import (
	"sync/atomic"
	"time"

	"github.com/APRSCN/aprsgo/internal/model"
	"github.com/APRSCN/aprsgo/internal/pkg/historydb"
)

const (
	statsRetention = 72 * time.Hour
	// statsInterval is the sampling period of the history series.
	statsInterval = 1 * time.Minute
	// staleWindow is the longest window still worth averaging. A longer one
	// means the sampler was not running for part of it (a SIGHUP reload, a
	// suspended process, a stalled scheduler), so the average would be spread
	// over time nobody measured: record a gap instead.
	staleWindow = 2 * statsInterval
)

// Stats holds the uplink's cumulative counters and per-second rates. It uses
// the shared atomic Counters type so the receive/send handlers, the rate
// updater and the status HTTP handler can touch it concurrently without a data
// race.
var Stats = new(model.Counters)

// lastRX holds the time the most recent packet was received from the uplink.
// It is read by the status handler and written by the receive handler, so it
// is published through an atomic pointer to avoid a data race.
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

// rate refreshes the published per-second rate fields. It ticks once a second
// so the cumulative totals behind Snapshot stay fresh; the rates themselves
// are only recomputed when an averaging window closes (see model.RateWindow).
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
			Stats.UpdateRates()
		}
	}
}

var StatsPacketRX *historydb.Series
var StatsPacketTX *historydb.Series
var StatsBytesRX *historydb.Series
var StatsBytesTX *historydb.Series

// windowRate returns the average per-second rate over a window given the
// cumulative totals at both ends. ok is false when the counter went backwards
// (a reset or wrap), meaning the window carries no usable value.
func windowRate(cur, prev uint64, elapsed float64) (value float64, ok bool) {
	if cur < prev || elapsed <= 0 {
		return 0, false
	}
	return float64(cur-prev) / elapsed, true
}

// recordRate appends one sample to s: the window's average rate, or a gap when
// the window is unusable. A gap keeps "we could not measure" distinct from a
// measured zero — an uplink that is down is not an uplink that is idle.
func recordRate(s *historydb.Series, cur, prev uint64, elapsed float64, usable bool) {
	value, ok := windowRate(cur, prev, elapsed)
	if !usable || !ok {
		s.RecordGap()
		return
	}
	s.Record(value)
}

// Sampling bookkeeping for stats(): the totals and wall clock at the previous
// sample. These are package-level so a SIGHUP reload — which stops and
// restarts the goroutine — continues the same measurement window instead of
// silently dropping the minute the reload happened in. The counters themselves
// survive a reload, so a window that spans one is still a real measurement.
// Stop waits for the old goroutine before a new one starts, so only one
// goroutine ever touches them.
var (
	statsLast   model.Statistics
	statsLastAt time.Time
)

// stats is the daemon to record stats data. It samples once a statsInterval,
// and each sample is the average per-second rate over that whole window
// (cumulative-counter delta divided by the window length), not the
// instantaneous rate at the tick — the same figure the status page publishes.
func stats() {
	defer mgrWG.Done()
	stop := currentStop() // capture locally; Reload re-arms the package var
	ticker := time.NewTicker(statsInterval)
	defer ticker.Stop()

	// First start only: open the window here. A restart keeps the window it
	// inherited.
	if statsLastAt.IsZero() {
		statsLast = Stats.Snapshot()
		statsLastAt = time.Now()
	}

	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			// Get time now
			now := time.Now()

			snap := Stats.Snapshot()
			elapsed := now.Sub(statsLastAt)

			// The window is only usable if an uplink was actually connected
			// and the sampler kept up with its own interval.
			uc := GetClient()
			usable := uc != nil && uc.Up() && elapsed <= staleWindow

			// Record packet and byte rates, rx and tx
			secs := elapsed.Seconds()
			recordRate(StatsPacketRX, snap.ReceivedPackets, statsLast.ReceivedPackets, secs, usable)
			recordRate(StatsBytesRX, snap.ReceivedBytes, statsLast.ReceivedBytes, secs, usable)
			recordRate(StatsPacketTX, snap.SentPackets, statsLast.SentPackets, secs, usable)
			recordRate(StatsBytesTX, snap.SentBytes, statsLast.SentBytes, secs, usable)

			statsLast = snap
			statsLastAt = now
		}
	}
}
