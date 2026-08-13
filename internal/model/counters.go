package model

import (
	"math"
	"sync/atomic"
	"time"
)

// RateWindow is the averaging window behind every published per-second rate.
// One definition is used everywhere — the status page, the client list and the
// history series all report the average over the last full minute, so the
// numbers on the page can never disagree with the numbers on the chart.
const RateWindow = time.Minute

// rateWarmup is the shortest window a rate may be published over. Before a
// counter has lived through a full RateWindow the rate is published over the
// (growing) window since it was created, so a freshly connected client shows
// traffic within seconds instead of a minute of zeroes. Windows shorter than
// this are skipped: a one-second window is exactly the integer-count jitter
// this averaging exists to remove.
const rateWarmup = 10 * time.Second

// Counters holds the concurrently-updated cumulative statistics for a client,
// listener, server or the global aggregate. The cumulative totals are atomic so
// they can be incremented from many goroutines without locking. The derived
// per-second rates are computed by a single updater goroutine and stored in
// plain fields; readers obtain a consistent view via Snapshot.
type Counters struct {
	// Cumulative totals (atomic; incremented from many goroutines).
	sentPackets     atomic.Uint64
	receivedPackets atomic.Uint64
	receivedDups    atomic.Uint64
	receivedErrors  atomic.Uint64
	receivedQDrop   atomic.Uint64
	sentBytes       atomic.Uint64
	receivedBytes   atomic.Uint64

	// Per-second rates, averaged over RateWindow and held as float64 bits.
	// Written only by UpdateRates (a single goroutine) and read by Snapshot
	// from other goroutines, so they are atomic.
	sendPacketRate atomic.Uint64
	recvPacketRate atomic.Uint64
	sendByteRate   atomic.Uint64
	recvByteRate   atomic.Uint64

	// Rate-calculation bookkeeping (only touched by UpdateRates).
	lastSentPackets     uint64
	lastReceivedPackets uint64
	lastSentBytes       uint64
	lastReceivedBytes   uint64
	// windowStart is when the current averaging window opened; zero until the
	// first UpdateRates call establishes the baseline.
	windowStart time.Time
	// warmedUp records that at least one full window has completed, after
	// which partial windows are no longer published.
	warmedUp bool
}

// AddSentPackets atomically adds to the sent-packet total.
func (c *Counters) AddSentPackets(n uint64) { c.sentPackets.Add(n) }

// AddReceivedPackets atomically adds to the received-packet total.
func (c *Counters) AddReceivedPackets(n uint64) { c.receivedPackets.Add(n) }

// AddReceivedDups atomically adds to the duplicate total.
func (c *Counters) AddReceivedDups(n uint64) { c.receivedDups.Add(n) }

// AddReceivedErrors atomically adds to the error total.
func (c *Counters) AddReceivedErrors(n uint64) { c.receivedErrors.Add(n) }

// AddReceivedQDrop atomically adds to the q-drop total.
func (c *Counters) AddReceivedQDrop(n uint64) { c.receivedQDrop.Add(n) }

// AddSentBytes atomically adds to the sent-byte total.
func (c *Counters) AddSentBytes(n uint64) { c.sentBytes.Add(n) }

// AddReceivedBytes atomically adds to the received-byte total.
func (c *Counters) AddReceivedBytes(n uint64) { c.receivedBytes.Add(n) }

// UpdateRates recomputes the per-second rates from the cumulative totals as an
// average over RateWindow. It is cheap to call often — callers may keep a
// one-second ticker so the cumulative totals they publish alongside stay
// fresh — because it only recomputes once a window has closed. It must be
// called by a single goroutine per Counters.
func (c *Counters) UpdateRates() {
	now := time.Now()

	// First call: take the baseline, publish nothing yet.
	if c.windowStart.IsZero() {
		c.baseline(now)
		return
	}

	elapsed := now.Sub(c.windowStart)
	closed := elapsed >= RateWindow
	if !closed && (c.warmedUp || elapsed < rateWarmup) {
		return
	}

	seconds := elapsed.Seconds()
	c.sendPacketRate.Store(rateBits(c.sentPackets.Load(), c.lastSentPackets, seconds))
	c.recvPacketRate.Store(rateBits(c.receivedPackets.Load(), c.lastReceivedPackets, seconds))
	c.sendByteRate.Store(rateBits(c.sentBytes.Load(), c.lastSentBytes, seconds))
	c.recvByteRate.Store(rateBits(c.receivedBytes.Load(), c.lastReceivedBytes, seconds))

	// A partial (warm-up) window keeps growing towards a full one; only a
	// closed window starts the next.
	if closed {
		c.baseline(now)
		c.warmedUp = true
	}
}

// baseline opens a new averaging window at the current totals.
func (c *Counters) baseline(now time.Time) {
	c.lastSentPackets = c.sentPackets.Load()
	c.lastReceivedPackets = c.receivedPackets.Load()
	c.lastSentBytes = c.sentBytes.Load()
	c.lastReceivedBytes = c.receivedBytes.Load()
	c.windowStart = now
}

// rateBits returns the per-second rate over the window as float64 bits. A
// counter that went backwards (it cannot while the process lives, but keeps
// the maths safe) yields zero.
func rateBits(cur, prev uint64, seconds float64) uint64 {
	if cur < prev || seconds <= 0 {
		return math.Float64bits(0)
	}
	return math.Float64bits(float64(cur-prev) / seconds)
}

// Snapshot returns a plain-value copy of the current statistics suitable for
// JSON serialisation and display.
func (c *Counters) Snapshot() Statistics {
	return Statistics{
		SentPackets:     c.sentPackets.Load(),
		ReceivedPackets: c.receivedPackets.Load(),
		ReceivedDups:    c.receivedDups.Load(),
		ReceivedErrors:  c.receivedErrors.Load(),
		ReceivedQDrop:   c.receivedQDrop.Load(),
		SentBytes:       c.sentBytes.Load(),
		ReceivedBytes:   c.receivedBytes.Load(),
		SendPacketRate:  math.Float64frombits(c.sendPacketRate.Load()),
		RecvPacketRate:  math.Float64frombits(c.recvPacketRate.Load()),
		SendByteRate:    math.Float64frombits(c.sendByteRate.Load()),
		RecvByteRate:    math.Float64frombits(c.recvByteRate.Load()),
	}
}
