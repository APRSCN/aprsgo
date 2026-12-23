package peer

import (
	"context"
	"net"
	"sync"
	"time"

	"github.com/APRSCN/aprsgo/internal/dataplane"
	"github.com/APRSCN/aprsgo/internal/infra/config"
	"github.com/APRSCN/aprsgo/internal/is2"
	"github.com/APRSCN/aprsgo/internal/upgrade"
)

// groupManager owns a peer group's transports (a shared UDP socket for UDP peers
// and a TCP listener for TCP peers) and the set of configured peers.
type groupManager struct {
	name     string
	spec     config.PeerGroupConfig
	peers    []*remotePeer
	serverID string
	keys     is2.Keys

	udpConn  *upgrade.UDPConn // nil when the group has no UDP peers
	tcpLn    net.Listener     // nil when the group has no TCP peers
	bindHost string
	bindPort int

	udpWriteMu  sync.Mutex
	stop        chan struct{}
	stopOnce    sync.Once
	lifecycleMu sync.Mutex
	ctx         context.Context
	cancel      context.CancelFunc
	dial        func(context.Context, string, string) (net.Conn, error)
	started     bool
	wg          sync.WaitGroup
}

// managers holds every active peer-group manager (empty until Init configures
// peers). It is replaced wholesale by Init and read by List/Stop, guarded by
// managersMu.
var (
	managers   []*groupManager
	managersMu sync.RWMutex
)

// hasUDP / hasTCP report whether the group includes any peer of that transport.
func (m *groupManager) hasUDP() bool {
	for _, p := range m.peers {
		if !p.tcp {
			return true
		}
	}
	return false
}

func (m *groupManager) hasTCP() bool {
	for _, p := range m.peers {
		if p.tcp {
			return true
		}
	}
	return false
}

// start is used when creating a standalone manager; reload prepares all groups
// before invoking launch on any of them.
func (m *groupManager) start() error {
	if err := m.bind(nil, nil); err != nil {
		return err
	}
	m.launch()
	return nil
}

func (m *groupManager) launch() {
	m.lifecycleMu.Lock()
	defer m.lifecycleMu.Unlock()
	select {
	case <-m.stop:
		return
	default:
	}
	if m.started {
		return
	}
	m.ctx, m.cancel = context.WithCancel(context.Background())
	if m.dial == nil {
		d := &net.Dialer{Timeout: 10 * time.Second}
		m.dial = d.DialContext
	}
	m.started = true
	if m.udpConn != nil {
		m.wg.Add(1)
		// Leave headroom for bursts while verifying signed frames
		_ = m.udpConn.SetReadBuffer(512 << 10)
		go m.udpReceiveLoop()
	}
	if m.tcpLn != nil {
		m.wg.Add(1)
		go m.tcpAcceptLoop()
		for _, p := range m.peers {
			if p.tcp {
				m.wg.Add(1)
				go m.tcpDialLoop(p)
			}
		}
	}
	m.wg.Add(1)
	go m.sampleRates()
	for _, p := range m.peers {
		p.counters.UpdateRates()
		p.sub = dataplane.Default.SubscribeWithOptions(dataplane.SubscriptionOptions{Name: "peer/" + m.name + "/" + p.name, Policy: dataplane.DropNewest, Feed: dataplane.RelayPackets})
		m.wg.Add(1)
		go m.sendLoop(p)
	}
}

// registerConn serialises peer admission with shutdown's connection snapshot.
func (m *groupManager) registerConn(p *remotePeer, conn net.Conn) bool {
	m.lifecycleMu.Lock()
	defer m.lifecycleMu.Unlock()
	select {
	case <-m.stop:
		_ = conn.Close()
		return false
	default:
	}
	p.addConn(conn)
	return true
}

func (m *groupManager) shutdown() {
	m.lifecycleMu.Lock()
	m.stopOnce.Do(func() { close(m.stop) })
	if m.cancel != nil {
		m.cancel()
	}
	if m.udpConn != nil {
		_ = m.udpConn.Close()
	}
	if m.tcpLn != nil {
		_ = m.tcpLn.Close()
	}
	// Close any open TCP peer connections so their read loops unblock.
	for _, p := range m.peers {
		p.connsMu.Lock()
		for c := range p.conns {
			_ = c.Close()
		}
		p.connsMu.Unlock()
	}
	for _, p := range m.peers {
		if p.sub != nil {
			p.sub.Stop()
		}
	}
	m.lifecycleMu.Unlock()
	m.wg.Wait()
}
