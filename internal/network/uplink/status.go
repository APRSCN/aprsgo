package uplink

import (
	"sort"
	"sync"
	"time"

	"github.com/APRSCN/aprsgo/internal/metrics"

	"github.com/APRSCN/aprsgo/internal/dataplane"
	"github.com/APRSCN/aprsgo/internal/is2"
	"github.com/APRSCN/aprsutils/client"
)

type groupStatus struct {
	binary                       *binaryUplink
	warnings                     dataplane.ClockWarnings
	mu                           sync.Mutex
	name                         string
	target                       uplinkTarget
	state                        string
	lastError                    string
	lastRX, unavailableSince     time.Time
	client                       *client.Client
	queue                        *dataplane.Subscription
	queueDropped, queueAbandoned uint64
	counters                     metrics.Counters
}

var groupsMu sync.RWMutex
var groups = make(map[string]*groupStatus)

// Info is a point-in-time view of a single uplink group
type Info struct {
	LocalAddr                       string
	Secure                          bool
	Link                            string
	RTT                             *is2.RTT
	Group, State, LastError         string
	Host, Mode, Protocol            string
	Port                            int
	ServerID, Server, RemoteAddr    string
	Up                              bool
	Since, LastRX, UnavailableSince time.Time
	Stats                           metrics.Statistics
	Queue                           dataplane.QueueStats
}

func registerGroup(name string) *groupStatus {
	g := &groupStatus{name: name, state: "waiting", unavailableSince: time.Now()}
	g.counters.UpdateRates()
	groupsMu.Lock()
	groups[name] = g
	groupsMu.Unlock()
	return g
}

func (g *groupStatus) setState(state string, err error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.state = state
	if err != nil {
		g.lastError = err.Error()
	}
}

// List returns active and reconnecting groups sorted by name
func List() []Info {
	groupsMu.RLock()
	defer groupsMu.RUnlock()
	out := make([]Info, 0, len(groups))
	for _, g := range groups {
		g.mu.Lock()
		up := g.target
		info := Info{Secure: up.secure, Group: g.name, State: g.state, LastError: g.lastError, Host: up.host, Port: up.port,
			UnavailableSince: g.unavailableSince, Mode: up.mode, Protocol: up.protocol, LastRX: g.lastRX, Stats: g.counters.Snapshot()}
		if g.binary != nil {
			info.Link = "is2"
			info.RTT = g.binary.probes.Stats(time.Now())
		}
		if c := g.client; c != nil {
			info.Up, info.ServerID, info.Server, info.RemoteAddr, info.Since = c.Up(), c.ServerID(), c.Server(), c.RemoteAddr(), c.Uptime()
			info.LocalAddr = c.LocalAddr()
			if !info.Up && info.State == "up" {
				info.State = "disconnected"
			}
		}
		if g.queue != nil {
			info.Queue = g.queue.Stats()
		}
		info.Queue.Dropped += g.queueDropped
		info.Queue.Abandoned += g.queueAbandoned
		g.mu.Unlock()
		out = append(out, info)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Group < out[j].Group })
	return out
}

// AnyUp reports whether any uplink has logged in successfully
func AnyUp() bool {
	for _, c := range activeClients() {
		if c.Up() {
			return true
		}
	}
	return false
}

func (g *groupStatus) watchQueue(c *client.Client, sub *dataplane.Subscription) {
	<-sub.Done()
	if err := sub.Err(); err != nil {
		g.setState("congested", err)
	}
	c.Close()
}
