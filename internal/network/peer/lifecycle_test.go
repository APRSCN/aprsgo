package peer

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/APRSCN/aprsgo/internal/dataplane"
	"github.com/APRSCN/aprsgo/internal/infra/logger"
	"go.uber.org/zap"
)

func TestMixedTransportBindFailureLeavesNoWorkersOrUDPPort(t *testing.T) {
	logger.L = zap.NewNop()
	blocker, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Close()
	m := &groupManager{bindHost: "127.0.0.1", bindPort: blocker.Addr().(*net.TCPAddr).Port, stop: make(chan struct{})}
	m.peers = []*remotePeer{
		{name: "udp", udpAddr: &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 12345}},
		{name: "tcp", tcp: true, tcpAddr: "127.0.0.1:12345", ip: net.ParseIP("127.0.0.1")},
	}
	if err := m.start(); err == nil {
		t.Fatal("occupied TCP address accepted")
	}
	done := make(chan struct{})
	go func() { m.shutdown(); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("failed startup left a running receiver")
	}
	udp, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: m.bindPort})
	if err != nil {
		t.Fatalf("failed startup retained UDP socket: %v", err)
	}
	_ = udp.Close()
}

func TestShutdownCancelsPendingPeerDial(t *testing.T) {
	logger.L = zap.NewNop()
	dataplane.Default = dataplane.NewBus(10)
	started := make(chan struct{})
	m := &groupManager{bindHost: "127.0.0.1", stop: make(chan struct{}), dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
		close(started)
		<-ctx.Done()
		return nil, ctx.Err()
	}}
	m.peers = []*remotePeer{{name: "tcp", tcp: true, tcpAddr: "unused:12345"}}
	if err := m.start(); err != nil {
		t.Fatal(err)
	}
	defer m.shutdown()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("dial did not start")
	}
	done := make(chan struct{})
	go func() { m.shutdown(); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("shutdown waited for dial timeout")
	}
	left, right := net.Pipe()
	defer right.Close()
	if m.registerConn(m.peers[0], left) {
		t.Fatal("stopped manager accepted a connection")
	}
	_ = right.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := right.Read(make([]byte, 1)); err == nil {
		t.Fatal("rejected connection remained open")
	}
}
