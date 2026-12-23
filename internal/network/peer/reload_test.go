package peer

import (
	"fmt"
	"net"
	"testing"
	"time"

	"github.com/APRSCN/aprsgo/internal/dataplane"
	"github.com/APRSCN/aprsgo/internal/infra/config"
	"github.com/APRSCN/aprsgo/internal/infra/logger"
	"go.uber.org/zap"
)

func fakeUDPPeer(t *testing.T) (*net.UDPConn, config.PeerConfig) {
	t.Helper()
	conn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.ParseIP("127.0.0.1")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn, config.PeerConfig{ID: "REMOTE", Host: "127.0.0.1", Port: conn.LocalAddr().(*net.UDPAddr).Port, Protocol: "udp"}
}

func setupPeerReload(t *testing.T, remote config.PeerConfig) config.StaticConfig {
	t.Helper()
	Stop()
	logger.L = zap.NewNop()
	dataplane.Default = dataplane.NewBus(100)
	cfg := testConfig()
	cfg.Server.Peer = config.PeerGroupConfig{Name: "test", Host: "127.0.0.1", Peers: []config.PeerConfig{remote}}
	config.Set(cfg)
	if err := Init(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(Stop)
	return cfg
}

func firstManager() *groupManager {
	managersMu.RLock()
	defer managersMu.RUnlock()
	return managers[0]
}

func applyPeerReload(t *testing.T, cfg config.StaticConfig) {
	t.Helper()
	commit, _, err := PrepareReload(cfg)
	if err != nil {
		t.Fatal(err)
	}
	config.Set(cfg)
	commit()
}

func expectPeerPacket(t *testing.T, ch <-chan *dataplane.Item) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(time.Second):
		t.Fatal("peer packet not delivered")
	}
}

func TestPeerReloadRetainsUnchangedAndReplacesUDPOnSamePort(t *testing.T) {
	_, remote := fakeUDPPeer(t)
	cfg := setupPeerReload(t, remote)
	old := firstManager()
	addr := old.udpConn.LocalAddr().(*net.UDPAddr)
	applyPeerReload(t, cfg)
	if firstManager() != old {
		t.Fatal("unchanged peer manager replaced")
	}
	next, remote := fakeUDPPeer(t)
	cfg.Server.Peer.Peers = []config.PeerConfig{remote}
	applyPeerReload(t, cfg)
	current := firstManager()
	if current == old || current.udpConn.LocalAddr().String() != addr.String() {
		t.Fatal("peer replacement did not keep bound port")
	}
	ch, unsub := dataplane.Default.Subscribe()
	defer unsub()
	if _, err := next.WriteToUDP([]byte("SRC>APRS,qAR,IGATE:>reloaded\r\n"), addr); err != nil {
		t.Fatal(err)
	}
	expectPeerPacket(t, ch)
	Stop()
	rebound, err := net.ListenUDP("udp", addr)
	if err != nil {
		t.Fatalf("replacement retained a duplicate FD: %v", err)
	}
	_ = rebound.Close()
}

func TestPeerPreparationFailureRetainsOldGroupAndClosesDuplicate(t *testing.T) {
	remoteConn, remote := fakeUDPPeer(t)
	cfg := setupPeerReload(t, remote)
	old := firstManager()
	addr := old.udpConn.LocalAddr().(*net.UDPAddr)
	blocker, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Close()
	cfg.Server.Peer.Name = "changed"
	cfg.Server.PeerGroups = []config.PeerGroupConfig{{Name: "blocked", Host: "127.0.0.1", Port: blocker.Addr().(*net.TCPAddr).Port, Peers: []config.PeerConfig{{ID: "OTHER", Host: "127.0.0.1", Port: 12345, Protocol: "tcp"}}}}
	if _, _, err := PrepareReload(cfg); err == nil {
		t.Fatal("occupied TCP bind accepted")
	}
	if firstManager() != old {
		t.Fatal("failed preparation replaced old group")
	}
	ch, unsub := dataplane.Default.Subscribe()
	defer unsub()
	_, err = remoteConn.WriteToUDP([]byte("SRC>APRS,qAR,IGATE:>after rollback\r\n"), addr)
	if err != nil {
		t.Fatal(err)
	}
	expectPeerPacket(t, ch)
	Stop()
	rebound, err := net.ListenUDP("udp", addr)
	if err != nil {
		t.Fatalf("rollback retained a duplicated FD: %v", err)
	}
	_ = rebound.Close()
}

func TestPeerTCPReplacementReleasesOldSessionAndKeepsListenPort(t *testing.T) {
	fake, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer fake.Close()
	remote := config.PeerConfig{ID: "REMOTE", Host: "127.0.0.1", Port: fake.Addr().(*net.TCPAddr).Port, Protocol: "tcp"}
	cfg := setupPeerReload(t, remote)
	accept := func() net.Conn {
		t.Helper()
		_ = fake.(*net.TCPListener).SetDeadline(time.Now().Add(time.Second))
		conn, err := fake.Accept()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		return conn
	}
	previous := accept()
	addr := firstManager().tcpLn.Addr().String()
	cfg.Server.Peer.Name = "replacement"
	applyPeerReload(t, cfg)
	_ = previous.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := previous.Read(make([]byte, 1)); err == nil {
		t.Fatal("old TCP session left open")
	} else if ne, ok := err.(net.Error); ok && ne.Timeout() {
		t.Fatal("old TCP session timed out instead of closing")
	}
	next := accept()
	if firstManager().tcpLn.Addr().String() != addr {
		t.Fatal("replacement moved listen address")
	}
	ch, unsub := dataplane.Default.Subscribe()
	defer unsub()
	_, err = fmt.Fprint(next, "SRC>APRS,qAR,IGATE:>new TCP session\r\n")
	if err != nil {
		t.Fatal(err)
	}
	expectPeerPacket(t, ch)
	Stop()
	rebound, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	_ = rebound.Close()
}
