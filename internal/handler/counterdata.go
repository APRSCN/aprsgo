package handler

import (
	"strings"
	"sync"
	"time"

	"github.com/APRSCN/aprsgo/internal/dataplane"
	"github.com/APRSCN/aprsgo/internal/metrics"
	"github.com/APRSCN/aprsgo/internal/network/listener"
	"github.com/APRSCN/aprsgo/internal/network/peer"
	"github.com/APRSCN/aprsgo/internal/network/uplink"
	"github.com/gofiber/fiber/v3"
)

type counterHistory struct {
	mu       sync.RWMutex
	interval time.Duration
	last     time.Time
	series   map[string]*metrics.Series
	previous map[string]uint64
}

func gauge(key string) bool {
	return key == "totals.clients" || strings.HasSuffix(key, "_rate")
}

func (h *counterHistory) configure(interval time.Duration) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.interval == interval {
		return
	}
	h.interval = interval
	h.series = make(map[string]*metrics.Series)
	h.previous = nil
	h.sample(time.Now())
}

func (h *counterHistory) tick(now time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if now.Sub(h.last) >= h.interval {
		h.sample(now)
	}
}

// The caller holds the history lock so a concurrent reload cannot publish a
// late sample from the previous interval
func (h *counterHistory) sample(now time.Time) {
	h.last = now
	interval := h.interval
	current := make(map[string]uint64)
	for k, v := range monitorTotals(listener.ListenersSnapshot(), uplink.List(), peer.List()) {
		current["totals."+k] = v
	}
	bus := dataplane.Default.Stats()
	current["dupecheck.uniques_out"] = bus.Uniques
	current["dupecheck.dupes_dropped"] = bus.Duplicates
	for key, value := range current {
		s := h.series[key]
		if s == nil {
			s = metrics.NewSeries(min(72*time.Hour, 4320*interval), interval)
			h.series[key] = s
		}
		if gauge(key) {
			s.Record(float64(value))
			continue
		}
		if before, ok := h.previous[key]; ok {
			if before > value {
				s.RecordGap()
			} else {
				s.Record(float64(value - before))
			}
		}
	}
	h.previous = current
}

func (h *counterHistory) serve(c fiber.Ctx) error {
	key := string(c.Request().URI().QueryString())
	h.mu.RLock()
	s, interval := h.series[key], h.interval
	h.mu.RUnlock()
	if s == nil {
		return c.SendStatus(fiber.StatusNotFound)
	}
	return c.JSON(struct {
		Gauge    int      `json:"gauge,omitempty"`
		Interval int      `json:"interval"`
		Values   [][2]any `json:"values"`
	}{bit(gauge(key)), int(interval / time.Second), s.ToSlice()})
}

// One sampler serves all status listeners, independent of HTTP request volume.
func (s *HTTPServer) sampleCounters() {
	defer close(s.sampleDone)
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-s.done:
			return
		case now := <-ticker.C:
			s.limit.history.tick(now)
		}
	}
}
