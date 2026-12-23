package listener

import (
	"crypto/tls"
	"errors"
	"sync"
	"sync/atomic"

	"github.com/APRSCN/aprsgo/internal/metrics"
	"github.com/APRSCN/aprsgo/internal/pkg/acl"
	"github.com/APRSCN/aprsgo/internal/security/trust"
	"github.com/APRSCN/aprsutils/client"
	"github.com/APRSCN/aprsutils/filter"
)

// errSCTPUnsupported is returned when SCTP is requested on a platform without
// SCTP support.
var errSCTPUnsupported = errors.New("SCTP is only supported on Linux")

// listenerPort combines immutable port settings with transport and counters.
type listenerPort struct {
	banner                string
	is2, upgrade, noIS2   bool
	directiveMode, quirks bool
	regionalFilter        bool
	Name                  string
	Type                  string
	Protocol              string
	Host                  string
	Port                  int
	Visible               string
	Filter                string
	mode                  client.Mode
	tlsConfig             *tls.Config
	authority             *trust.Authority
	requireCert, hasCRL   bool

	// Counts are maintained by the transport and read by status snapshots.
	onlineClient atomic.Int64
	peakClient   atomic.Int64

	// compiledFilter is the listener-level filter (compiled once from Filter).
	compiledFilter *filter.Filter

	// acl is the compiled access-control list (nil = allow all).
	acl *acl.List

	// maxClients caps simultaneous clients on this listener (0 = no per-port
	// cap; the global cap still applies).
	maxClients int
	// Reader and output budgets in bytes. Output includes in-flight writes
	ibufBytes int
	obufBytes int
	// dupefeed is receive-only and delivers only duplicate packets.
	dupefeed bool

	tcpServer *tcpServer // TCP server (nil for UDP listeners)
	udpServer *udpServer // UDP submit/downstream transport (nil for TCP listeners)

	// stats publishes immutable transport samples to status readers.
	stats atomic.Pointer[metrics.Statistics]
}

// SetStats atomically publishes a new statistics snapshot for this listener.
func (l *listenerPort) SetStats(s metrics.Statistics) {
	l.stats.Store(&s)
}

// Stats returns the latest statistics snapshot (zero value if none published).
func (l *listenerPort) Stats() metrics.Statistics {
	if p := l.stats.Load(); p != nil {
		return *p
	}
	return metrics.Statistics{}
}

// OnlineClient returns the current number of connected clients.
func (l *listenerPort) OnlineClient() int { return int(l.onlineClient.Load()) }

// PeakClient returns the peak number of simultaneous clients observed.
func (l *listenerPort) PeakClient() int { return int(l.peakClient.Load()) }

// setOnlineClient publishes the current client count and bumps the peak.
func (l *listenerPort) setOnlineClient(n int) {
	l.onlineClient.Store(int64(n))
	for {
		peak := l.peakClient.Load()
		if int64(n) <= peak || l.peakClient.CompareAndSwap(peak, int64(n)) {
			return
		}
	}
}

// stop shuts down whichever underlying server this listener owns.
func (l *listenerPort) stop() {
	if l.tcpServer != nil {
		l.tcpServer.Stop()
	}
	if l.udpServer != nil {
		l.udpServer.Stop()
	}
}

// ports records all listeners. It is replaced wholesale during reload (on
// startup and SIGHUP reload) and read by many goroutines, so all access must
// go through portsMu.
var ports = make([]*listenerPort, 0)

// portsMu guards the ports slice (its header), not the individual
// listenerPort structs, whose own fields are independently synchronised.
var portsMu sync.RWMutex

// snapshotListeners returns a shallow copy of the ports slice taken under
// the read lock, so callers can iterate without holding the lock.
func snapshotListeners() []*listenerPort {
	portsMu.RLock()
	defer portsMu.RUnlock()
	out := make([]*listenerPort, len(ports))
	copy(out, ports)
	return out
}

// ListenerSnapshot contains status values, never mutable transport objects.
type ListenerSnapshot struct {
	MaxClients                                  int
	Connects                                    uint64
	IS2, Upgrade, RegionalFilter                bool
	Name, Type, Protocol, Host, Visible, Filter string
	Port, OnlineClient, PeakClient              int
	Stats                                       metrics.Statistics
}

// ListenersSnapshot returns independent client counts and traffic for each bound port.
func ListenersSnapshot() []ListenerSnapshot {
	current := snapshotListeners()
	out := make([]ListenerSnapshot, 0, len(current))
	for _, l := range current {
		var connects uint64
		stats := l.Stats()
		if l.tcpServer != nil {
			connects = l.tcpServer.connects.Load()
			stats = l.tcpServer.stats.Snapshot()
		}
		if l.udpServer != nil {
			stats = l.udpServer.stats.Snapshot()
		}
		out = append(out, ListenerSnapshot{MaxClients: l.maxClients, Connects: connects, RegionalFilter: l.regionalFilter, IS2: l.is2, Upgrade: l.upgrade, Name: l.Name, Type: l.Type, Protocol: l.Protocol,
			Host: l.Host, Port: l.Port, Visible: l.Visible, Filter: l.Filter,
			OnlineClient: l.OnlineClient(), PeakClient: l.PeakClient(), Stats: stats})
	}
	return out
}
