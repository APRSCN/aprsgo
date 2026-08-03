package uplink

import (
	"sync/atomic"
	"time"

	"github.com/APRSCN/aprsgo/internal/model"
	"github.com/APRSCN/aprsgo/internal/pkg/historydb"
)

const statsRetention = 72 * time.Hour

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

// rate refreshes the per-second rate fields once a second.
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

var StatsPacketRX *historydb.MapFloat64History
var StatsPacketTX *historydb.MapFloat64History
var StatsBytesRX *historydb.MapFloat64History
var StatsBytesTX *historydb.MapFloat64History

// windowRate returns the average per-second rate over a window given the
// cumulative totals at both ends. A zero is returned if the counter went
// backwards (cannot happen while the process lives, but keeps the maths safe).
func windowRate(cur, prev uint64, elapsed float64) float64 {
	if cur < prev || elapsed <= 0 {
		return 0
	}
	return float64(cur-prev) / elapsed
}

// stats is the daemon to record stats data. Each sample is the average rate
// over the whole window since the previous sample (cumulative-counter delta
// divided by elapsed time), not the instantaneous 1-second rate at the tick.
// Sampling the instantaneous rate made the charts dip to zero whenever the
// tick happened to land on a quiet second.
func stats() {
	defer mgrWG.Done()
	stop := currentStop() // capture locally; Reload re-arms the package var
	ticker := time.NewTicker(1 * time.Minute)
	defer ticker.Stop()

	// Window bookkeeping: totals and wall clock at the previous sample.
	last := Stats.Snapshot()
	lastAt := time.Now()

	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			// Get time now
			now := time.Now()
			key := float64(now.UnixNano()) / 1e9

			snap := Stats.Snapshot()
			elapsed := now.Sub(lastAt).Seconds()

			// Record packet rx rate
			StatsPacketRX.Record(key, windowRate(snap.ReceivedPackets, last.ReceivedPackets, elapsed))
			StatsPacketRX.ClearByKey(statsRetention.Seconds())

			// Record bytes rx rate
			StatsBytesRX.Record(key, windowRate(snap.ReceivedBytes, last.ReceivedBytes, elapsed))
			StatsBytesRX.ClearByKey(statsRetention.Seconds())

			// Record packet tx rate
			StatsPacketTX.Record(key, windowRate(snap.SentPackets, last.SentPackets, elapsed))
			StatsPacketTX.ClearByKey(statsRetention.Seconds())

			// Record bytes tx rate
			StatsBytesTX.Record(key, windowRate(snap.SentBytes, last.SentBytes, elapsed))
			StatsBytesTX.ClearByKey(statsRetention.Seconds())

			last = snap
			lastAt = now
		}
	}
}
