package peer

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/APRSCN/aprsgo/internal/infra/config"
	"github.com/APRSCN/aprsgo/internal/is2"
	"github.com/APRSCN/aprsgo/internal/upgrade"
)

var managerLifecycleMu sync.Mutex

func bindAddress(host string, port int) string {
	return net.JoinHostPort(strings.Trim(host, "[]"), strconv.Itoa(port))
}

func configuredGroups(cfg config.StaticConfig) []config.PeerGroupConfig {
	groups := make([]config.PeerGroupConfig, 0, len(cfg.Server.PeerGroups)+1)
	if legacy := cfg.Server.Peer; len(legacy.Peers) > 0 {
		if legacy.Name == "" {
			legacy.Name = "default"
		}
		groups = append(groups, legacy)
	}
	for _, group := range cfg.Server.PeerGroups {
		if len(group.Peers) > 0 {
			groups = append(groups, group)
		}
	}
	return groups
}

func buildManager(ctx context.Context, gc config.PeerGroupConfig) (*groupManager, error) {
	m := &groupManager{name: gc.Name, spec: gc, bindHost: gc.Host, bindPort: gc.Port, stop: make(chan struct{})}
	for _, p := range gc.Peers {
		host := strings.Trim(p.Host, "[]")
		ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
		if err != nil {
			return nil, fmt.Errorf("resolve peer %q: %w", p.Name, err)
		}
		if len(ips) == 0 {
			return nil, fmt.Errorf("peer %q has no resolved addresses", p.Name)
		}
		addr := &net.UDPAddr{IP: ips[0].IP, Zone: ips[0].Zone, Port: p.Port}
		rp := &remotePeer{name: p.Name, id: p.ID}
		switch p.Protocol {
		case "tcp":
			rp.tcp, rp.ip, rp.tcpAddr = true, ips[0].IP, addr.String()
		case "", "udp":
			rp.udpAddr = addr
		default:
			return nil, fmt.Errorf("peer %q has unsupported protocol %q", p.Name, p.Protocol)
		}
		m.peers = append(m.peers, rp)
	}
	return m, nil
}

// bind prepares sockets without launching workers. A replacement manager may
// duplicate a live same-address socket, keeping rollback possible until commit.
func (m *groupManager) bind(oldUDP *upgrade.UDPConn, oldTCP net.Listener) error {
	m.lifecycleMu.Lock()
	defer m.lifecycleMu.Unlock()
	select {
	case <-m.stop:
		return net.ErrClosed
	default:
	}
	if m.started || m.udpConn != nil || m.tcpLn != nil {
		return errors.New("peer manager already bound")
	}
	addr := bindAddress(m.bindHost, m.bindPort)
	if m.hasUDP() {
		var err error
		if oldUDP != nil {
			m.udpConn, err = upgrade.CloneUDP(addr, oldUDP)
		} else {
			m.udpConn, err = upgrade.ListenUDP(addr)
		}

		if err != nil {
			return err
		}
	}
	if m.hasTCP() {
		var err error
		if oldTCP != nil {
			m.tcpLn, err = upgrade.CloneTCP(addr, oldTCP)
		} else {
			m.tcpLn, err = upgrade.ListenTCP(addr)
		}
		if err != nil {
			if m.udpConn != nil {
				_ = m.udpConn.Close()
				m.udpConn = nil
			}
			return err
		}
	}
	return nil
}

// PrepareReload preserves unchanged groups. Changed groups reserve their new
// sockets before the old workers are stopped; failed preparation retains all
// running groups. TCP sessions in a changed group reconnect after commit.
func PrepareReload(cfg config.StaticConfig) (commit, rollback func(), err error) {
	managerLifecycleMu.Lock()
	managersMu.RLock()
	old := append([]*groupManager(nil), managers...)
	managersMu.RUnlock()
	oldUDP, oldTCP := make(map[string]*upgrade.UDPConn), make(map[string]net.Listener)
	for _, m := range old {
		addr := bindAddress(m.bindHost, m.bindPort)
		if m.udpConn != nil {
			oldUDP[addr] = m.udpConn
		}
		if m.tcpLn != nil {
			oldTCP[addr] = m.tcpLn
		}
	}
	var built, added []*groupManager
	retained, seen := make(map[*groupManager]bool), make(map[string]bool)
	rollback = func() {
		for _, m := range added {
			m.shutdown()
		}
		managerLifecycleMu.Unlock()
	}
	fail := func(err error) (func(), func(), error) { rollback(); return nil, nil, err }
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, gc := range configuredGroups(cfg) {
		addr := bindAddress(gc.Host, gc.Port)
		protocols := make(map[string]bool)
		for _, p := range gc.Peers {
			protocol := p.Protocol
			if protocol == "" {
				protocol = "udp"
			}
			protocols[protocol] = true
		}
		for protocol := range protocols {
			key := protocol + ":" + addr
			if seen[key] {
				return fail(fmt.Errorf("duplicate peer bind %s", key))
			}
			seen[key] = true
		}
		m, err := buildManager(ctx, gc)
		if err != nil {
			return fail(err)
		}
		m.serverID = cfg.Server.ID
		m.keys = is2.Keys{ByID: maps.Clone(cfg.Server.PeerKeys), Transmit: cfg.Server.PeerKeyTransmit}
		var same *groupManager
		for _, previous := range old {
			if previous.serverID == m.serverID && previous.keys.Transmit == m.keys.Transmit &&
				maps.Equal(previous.keys.ByID, m.keys.ByID) &&
				reflect.DeepEqual(previous.spec, gc) && sameAddresses(previous, m) {
				same = previous
				break
			}
		}
		if same != nil {
			retained[same] = true
			built = append(built, same)
			continue
		}
		added = append(added, m)
		if err = m.bind(oldUDP[addr], oldTCP[addr]); err != nil {
			return fail(fmt.Errorf("bind peer group %q: %w", gc.Name, err))
		}
		built = append(built, m)
	}
	commit = func() {
		defer managerLifecycleMu.Unlock()
		for _, m := range old {
			if !retained[m] {
				m.shutdown()
			}
		}
		managersMu.Lock()
		managers = built
		managersMu.Unlock()
		for _, m := range added {
			m.launch()
		}
	}
	return commit, rollback, nil
}

// Init starts the configured peer groups or returns a preparation error.
func Init() error { return Reload() }

// Reload replaces the peer groups only after every socket has been reserved.
func Reload() error {
	commit, _, err := PrepareReload(config.Get())
	if err != nil {
		return err
	}
	commit()
	return nil
}

// Stop closes peer sockets and waits for their workers to exit.
func Stop() {
	managerLifecycleMu.Lock()
	defer managerLifecycleMu.Unlock()
	managersMu.Lock()
	current := managers
	managers = nil
	managersMu.Unlock()
	for _, m := range current {
		m.shutdown()
	}
}

func sameAddresses(a, b *groupManager) bool {
	if len(a.peers) != len(b.peers) {
		return false
	}
	for i, peer := range a.peers {
		if peer.addrString() != b.peers[i].addrString() {
			return false
		}
	}
	return true
}
