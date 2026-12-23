package is2

import (
	"sync"
	"time"
)

// Probes tracks one outstanding request and the last minute of samples.
type Probes struct {
	mu   sync.Mutex
	id   uint32
	sent time.Time
	ring [15]sample
	next int
}

type sample struct {
	at    time.Time
	delay time.Duration
}

// RTT reports the recent measurement window in seconds and latency in ms.
type RTT struct {
	Samples int     `json:"rtt_samples"`
	Period  int     `json:"rtt_period"`
	Mean    float64 `json:"rtt_avg"`
	Peak    float64 `json:"rtt_max"`
}

// Start supersedes the previous request.
func (p *Probes) Start(now time.Time) uint32 {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.id++
	p.sent = now
	return p.id
}

// Reply accepts only the current request, once.
func (p *Probes) Reply(id uint32, now time.Time) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.id != id || p.sent.IsZero() || now.Before(p.sent) {
		return false
	}
	p.ring[p.next] = sample{now, now.Sub(p.sent)}
	p.next = (p.next + 1) % len(p.ring)
	p.sent = time.Time{}
	return true
}

// Stats returns nil until the peer has answered a recent probe.
func (p *Probes) Stats(now time.Time) *RTT {
	p.mu.Lock()
	defer p.mu.Unlock()
	var r RTT
	for _, s := range p.ring {
		if s.at.IsZero() || now.Sub(s.at) > time.Minute {
			continue
		}
		ms := float64(s.delay) / float64(time.Millisecond)
		r.Samples++
		r.Mean += ms
		r.Peak = max(r.Peak, ms)
		r.Period = max(r.Period, int(now.Sub(s.at)/time.Second))
	}
	if r.Samples == 0 {
		return nil
	}
	r.Mean /= float64(r.Samples)
	return &r
}
