package metrics

import (
	"math"
	"sync"
	"sync/atomic"
	"time"
)

// RateWindow is the target interval for rate samples. Windows begin at the
// first UpdateRates call; they are not aligned across Counters or history series.
const RateWindow = time.Minute

// rateWarmup allows partial samples after ten seconds in the first window.
const rateWarmup = 10 * time.Second

// Counters supports concurrent increments, rate sampling and snapshots.
// Totals are atomic; rateMu serialises the sampling window bookkeeping.
type Counters struct {
	// Cumulative totals.
	sentPackets     atomic.Uint64
	sendErrors      atomic.Uint64
	droppedPackets  atomic.Uint64
	queueOverflows  atomic.Uint64
	receivedPackets atomic.Uint64
	receivedDups    atomic.Uint64
	receivedErrors  atomic.Uint64
	receivedQDrop   atomic.Uint64
	sentBytes       atomic.Uint64
	receivedBytes   atomic.Uint64

	// Rates stored as float64 bits, published by UpdateRates.
	sendPacketRate atomic.Uint64
	recvPacketRate atomic.Uint64
	sendByteRate   atomic.Uint64
	recvByteRate   atomic.Uint64

	// Rate-calculation bookkeeping guarded by rateMu.
	rateMu              sync.Mutex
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

// AddSendErrors records failed output operations.
func (c *Counters) AddSendErrors(n uint64) { c.sendErrors.Add(n) }

// AddDroppedPackets records discarded packets.
func (c *Counters) AddDroppedPackets(n uint64) { c.droppedPackets.Add(n) }

// AddQueueOverflows records output queue exhaustion events.
func (c *Counters) AddQueueOverflows(n uint64) { c.queueOverflows.Add(n) }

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

// UpdateRates publishes a cumulative-counter delta divided by elapsed time.
// After warmup, rates change only when a full window closes. Concurrent calls
// share the same window; cumulative totals update independently of sampling.
func (c *Counters) UpdateRates() {
	c.rateMu.Lock()
	defer c.rateMu.Unlock()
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

// rateBits returns float64 rate bits, or zero for a reset or invalid interval.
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
		SendErrors:      c.sendErrors.Load(),
		DroppedPackets:  c.droppedPackets.Load(),
		QueueOverflows:  c.queueOverflows.Load(),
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
