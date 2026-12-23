package is2

import (
	"math/bits"
	"time"
)

// FrameStats reports per-neighbour frame counts. Late arrivals and duplicates
// are diagnostics only. Packet deduplication remains a separate operation.
type FrameStats struct {
	Received       uint64 `json:"is2_frames_rx"`
	Sent           uint64 `json:"is2_frames_tx"`
	Rejected       uint64 `json:"is2_frames_rejected"`
	Lost           uint64 `json:"is2_frames_lost"`
	Duplicates     uint64 `json:"is2_frames_dupe"`
	Late           uint64 `json:"is2_frames_late"`
	RecentReceived uint64 `json:"is2_frames_rx_recent"`
	RecentLost     uint64 `json:"is2_frames_lost_recent"`
	Period         int    `json:"is2_frames_recent_period"`
}

type bucket struct {
	second   int64
	rx, lost uint64
}

// Sequence is owned by one neighbour under its link lock. Bit i is the frame
// i places behind the high-water mark, counting modulo 2^32.
type Sequence struct {
	counts                      FrameStats
	started, last               time.Time
	top                         uint32
	accounted, expired          uint64
	runStart, runEnd, runLength uint32
	runDuplicates, runLate      uint64
	recent                      [300]bucket
}

// Rejected counts an unauthenticated datagram.
func (s *Sequence) Rejected() { s.counts.Rejected++ }

// Sent counts a successful frame write.
func (s *Sequence) Sent() { s.counts.Sent++ }

func (s *Sequence) bucket(now time.Time) *bucket {
	sec := now.Unix()
	b := &s.recent[uint64(sec)%uint64(len(s.recent))]
	if b.second != sec {
		*b = bucket{second: sec}
	}
	return b
}

func (s *Sequence) lost(now time.Time, count uint64) {
	s.counts.Lost += count
	s.bucket(now).lost += count
}

// Expire settles outstanding gaps after ten seconds without a newer frame.
func (s *Sequence) Expire(now time.Time) {
	if s.last.IsZero() || now.Sub(s.last) < 10*time.Second || ^s.accounted == 0 {
		return
	}
	s.lost(now, uint64(bits.OnesCount64(^s.accounted)))
	s.expired |= ^s.accounted
	s.accounted = ^uint64(0)
}

func (s *Sequence) reset(n uint32, now time.Time) {
	s.top, s.last = n, now
	s.accounted, s.expired = ^uint64(0), 0
	s.runLength = 0
}

// Receive adds one authenticated sequence number to the loss window.
func (s *Sequence) Receive(n uint32, now time.Time) {
	s.Expire(now)
	s.counts.Received++
	s.bucket(now).rx++
	if s.started.IsZero() {
		s.started = now
		s.reset(n, now)
		return
	}
	delta := int32(n - s.top)
	if delta > 0 {
		step := uint64(delta)
		if step >= 64 && n < 64 {
			s.reset(n, now)
			return
		}
		// Only frames leaving the window become permanently lost
		ack := bits.OnesCount64(s.accounted >> (64 - min(64, step)))
		s.lost(now, step-uint64(ack))
		s.accounted = (s.accounted << step) | 1
		s.expired <<= step
		s.top, s.last, s.runLength = n, now, 0
		return
	}
	behind := s.top - n
	bit := uint64(1) << behind
	if behind < 64 && s.accounted&bit == 0 {
		s.accounted |= bit
		s.runLength = 0
		return
	}
	if s.expired&bit != 0 {
		s.counts.Late++
		s.expired &^= bit
		s.runLength = 0
		return
	}
	duplicate := behind < 64
	if duplicate {
		s.counts.Duplicates++
	} else {
		s.counts.Late++
	}
	if duplicate && n >= 64 {
		s.runLength = 0
		return
	}
	// A small run near zero, or a full window far behind, indicates a
	// restart. Undo any tentative duplicate or late counts for that run.
	if s.runLength == 0 || n == s.runEnd || n-s.runEnd > 64 {
		s.runStart, s.runLength = n, 0
		s.runDuplicates, s.runLate = 0, 0
	}
	s.runEnd = n
	s.runLength++
	if duplicate {
		s.runDuplicates++
	} else {
		s.runLate++
	}
	if s.runLength >= 64 || s.runStart < 64 && s.runLength >= 4 {
		s.counts.Duplicates -= s.runDuplicates
		s.counts.Late -= s.runLate
		s.reset(n, now)
	}
}

// Stats combines cumulative counts with a rolling five-minute window.
func (s *Sequence) Stats(now time.Time) FrameStats {
	s.Expire(now)
	out := s.counts
	if !s.started.IsZero() {
		out.Period = min(len(s.recent), max(0, int(now.Sub(s.started)/time.Second)))
	}
	for _, b := range s.recent {
		if age := now.Unix() - b.second; age >= 0 && age < int64(len(s.recent)) {
			out.RecentReceived += b.rx
			out.RecentLost += b.lost
		}
	}
	return out
}
