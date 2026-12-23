package listener

import (
	"sync"
	"time"

	"github.com/APRSCN/aprsgo/internal/dataplane"
	"github.com/APRSCN/aprsgo/internal/is2"
	"github.com/APRSCN/aprsgo/internal/metrics"
)

// ClientSnapshot is a value copy of one inbound session.
type ClientSnapshot struct {
	Verification         int
	RTT                  *is2.RTT
	Hidden               bool
	Protocol, Mode, Link string
	At                   string
	Port                 int
	ID                   string
	Verified             bool
	Addr                 string
	Uptime               time.Time
	Last                 time.Time // last received from the client
	LastTX               time.Time // last sent to the client
	Software             string
	Version              string
	Filter               string
	OutQ                 int
	MsgRcpts             int
	UDPPort              uint16

	Stats metrics.Statistics
	Queue dataplane.QueueStats
}

var snapshotMu sync.RWMutex
var clientSnapshots []ClientSnapshot

// ClientsSnapshot returns independent values; callers cannot mutate the cache.
func ClientsSnapshot() []ClientSnapshot {
	snapshotMu.RLock()
	defer snapshotMu.RUnlock()
	clients := append([]ClientSnapshot(nil), clientSnapshots...)
	for i := range clients {
		if clients[i].RTT != nil {
			value := *clients[i].RTT
			clients[i].RTT = &value
		}
	}
	return clients
}

func sampleClientsLoop(stop <-chan struct{}) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			sampleClients()
		}
	}
}

func sampleClients() {
	// Serialise the entire sampling pass so a pre-reload pass cannot
	// overwrite a new visibility policy after the reload has committed.
	snapshotMu.Lock()
	defer snapshotMu.Unlock()
	clientSnapshots = LiveClients()
}

// LiveClients returns the current sessions for supervisor status queries.
func LiveClients() []ClientSnapshot {
	// The count is a capacity hint. Accepts and closes can race the walk
	snapshots := make([]ClientSnapshot, 0, GlobalClientCount())
	for _, l := range snapshotListeners() {
		if l.tcpServer == nil {
			continue
		}
		for _, c := range l.tcpServer.sessions() {
			if snapshot, ok := c.snapshot(l); ok {
				snapshots = append(snapshots, snapshot)
			}
		}
	}
	return snapshots
}

func (c *clientSession) snapshot(l *listenerPort) (ClientSnapshot, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.conn == nil {
		return ClientSnapshot{}, false
	}
	var lastTX time.Time
	if ns := c.lastTX.Load(); ns != 0 {
		lastTX = time.Unix(0, ns)
	}
	var queue dataplane.QueueStats
	if c.subscription != nil {
		queue = c.subscription.Stats()
	}
	link := ""
	var rtt *is2.RTT
	if c.binary.Load() {
		link = "is2"
		rtt = c.probes.Stats(time.Now())
	}
	return ClientSnapshot{
		Link: link, RTT: rtt, Verification: int(c.verification), Hidden: l.Visible == "hidden", Protocol: l.Protocol, Mode: l.Type,
		At: c.conn.LocalAddr().String(), Port: l.Port, ID: c.callSign, Verified: c.verified,
		Addr: c.conn.RemoteAddr().String(), Uptime: c.uptime, Last: c.lastActive, LastTX: lastTX,
		Software: c.software, Version: c.version, Filter: c.filter, OutQ: int(c.outQBytes.Load()),
		MsgRcpts: int(c.msgRcpts.Load()), UDPPort: c.udpDestination.Port(), Stats: c.stats.Snapshot(), Queue: queue,
	}, true
}
