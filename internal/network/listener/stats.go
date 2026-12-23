package listener

import (
	"time"

	"github.com/APRSCN/aprsgo/internal/metrics"
)

// Global statistics for all servers (atomic counters; lock-free increments).
var globalStats metrics.Counters

// GlobalStats returns a snapshot of the process-wide packet/byte counters.
func GlobalStats() metrics.Statistics { return globalStats.Snapshot() }

// GlobalClientCount returns the number of currently connected TCP clients.
func GlobalClientCount() int { return int(globalClients.Load()) }

// updateStats republishes the listener's statistics once a second so the
// cumulative totals on the status page stay live. The per-second rates inside
// them are recomputed by UpdateRates only when an averaging window closes, so
// they are minute averages rather than one-second jitter.
func (s *tcpServer) updateStats() {
	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			s.stats.UpdateRates()
			if l := s.owner.Load(); l != nil {
				l.SetStats(s.stats.Snapshot())
			}

			// Update per-client rates and publish global rates.
			s.updateClientRates()
			globalStats.UpdateRates()
		case <-s.stopChan:
			return
		}
	}
}

// updateClientRates updates rates for all connected clients
func (s *tcpServer) updateClientRates() {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for c := range s.clients {
		c.stats.UpdateRates()
	}
}
