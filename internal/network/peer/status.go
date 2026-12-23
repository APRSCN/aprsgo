package peer

import (
	"time"

	"github.com/APRSCN/aprsgo/internal/is2"
	"github.com/APRSCN/aprsgo/internal/metrics"

	"github.com/APRSCN/aprsgo/internal/dataplane"
)

// Info is a point-in-time view of a configured peer
type Info struct {
	Link, Software                                    string
	Verified                                          int
	RTT                                               *is2.RTT
	Frames                                            *is2.FrameStats
	Group, Name, ID, Addr, Protocol, State, LastError string
	Connections                                       int
	DialAttempts                                      uint64
	LastRX, LastTX                                    time.Time
	Stats                                             metrics.Statistics
	Queue                                             dataplane.QueueStats
}

func timeFromNS(ns int64) time.Time {
	if ns == 0 {
		return time.Time{}
	}
	return time.Unix(0, ns)
}

// List gathers the current peer connections and traffic counters
func List() []Info {
	managersMu.RLock()
	defer managersMu.RUnlock()
	var out []Info
	for _, m := range managers {
		m.lifecycleMu.Lock()
		for _, p := range m.peers {
			info := Info{Verified: 1, Group: m.name, Name: p.name, ID: p.id, Addr: p.addrString(), Protocol: "udp", State: "connectionless",
				LastRX: timeFromNS(p.lastRX.Load()), LastTX: timeFromNS(p.lastTX.Load())}
			p.connsMu.Lock()
			info.Connections, info.DialAttempts, info.LastError = len(p.conns), p.attempts, p.lastError
			p.connsMu.Unlock()
			if p.tcp {
				info.Protocol, info.State = "tcp", "disconnected"
				if info.Connections > 0 {
					info.State = "connected"
				}
			}
			select {
			case <-m.stop:
				info.State = "stopped"
			default:
			}
			if !p.tcp {
				p.describe(&info, time.Now())
			}
			info.Stats = p.counters.Snapshot()
			if p.sub != nil {
				info.Queue = p.sub.Stats()
			}
			out = append(out, info)
		}
		m.lifecycleMu.Unlock()
	}
	return out
}

func (p *remotePeer) recordError(err error) {
	p.connsMu.Lock()
	p.lastError = err.Error()
	p.connsMu.Unlock()
}

func (p *remotePeer) recordWrite(n int, err error) {
	p.recordDatagram(n, err, 1)
}

func (p *remotePeer) recordDatagram(n int, err error, packets uint64) {
	if n > 0 {
		p.counters.AddSentBytes(uint64(n))
		p.lastTX.Store(time.Now().UnixNano())
	}
	if err != nil {
		p.counters.AddSendErrors(1)
		p.counters.AddDroppedPackets(packets)
		p.recordError(err)
		return
	}
	p.counters.AddSentPackets(packets)
}

func (m *groupManager) sampleRates() {
	defer m.wg.Done()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-m.stop:
			return
		case now := <-ticker.C:
			for _, p := range m.peers {
				p.counters.UpdateRates()
				if !p.tcp && m.keys.Enabled() {
					m.maintain(p, now)
				}
			}
		}
	}
}
