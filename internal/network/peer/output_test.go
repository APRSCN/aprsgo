package peer

import (
	"bufio"
	"errors"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/APRSCN/aprsgo/internal/dataplane"
	"github.com/APRSCN/aprsutils/parser"
)

type stalledConn struct {
	net.Conn
	once    sync.Once
	entered chan struct{}
}

func (c *stalledConn) Write(p []byte) (int, error) {
	c.once.Do(func() { close(c.entered) })
	return c.Conn.Write(p)
}

func TestSlowPeerDoesNotBlockOtherPeer(t *testing.T) {
	b := dataplane.NewBus(1)
	slowLocal, slowRemote := net.Pipe()
	defer slowRemote.Close()
	fastLocal, fastRemote := net.Pipe()
	defer fastRemote.Close()
	slowConn := &stalledConn{Conn: slowLocal, entered: make(chan struct{})}
	slow := &remotePeer{tcp: true, conns: map[net.Conn]struct{}{slowConn: {}}, sub: b.SubscribeWithOptions(dataplane.SubscriptionOptions{Policy: dataplane.DropNewest, Feed: dataplane.RelayPackets})}
	fast := &remotePeer{tcp: true, conns: map[net.Conn]struct{}{fastLocal: {}}, sub: b.SubscribeWithOptions(dataplane.SubscriptionOptions{Policy: dataplane.DropNewest, Feed: dataplane.RelayPackets})}
	m := &groupManager{stop: make(chan struct{}), peers: []*remotePeer{slow, fast}}
	for _, p := range m.peers {
		m.wg.Add(1)
		go m.sendLoop(p)
	}
	defer m.shutdown()
	_ = fastRemote.SetReadDeadline(time.Now().Add(2 * time.Second))
	r := bufio.NewReader(fastRemote)
	for _, raw := range []string{"SRC>APRS:>one", "SRC>APRS:>two", "SRC>APRS:>three"} {
		b.Publish(parser.Parsed{Raw: raw}, dataplane.Origin{Kind: dataplane.Downstream})
		if line, err := r.ReadString('\n'); err != nil || line != raw+"\r\n" {
			t.Fatalf("fast peer: %q %v", line, err)
		}
		<-slowConn.entered
	}
	if got := slow.sub.Stats(); got.Dropped != 1 || got.Pending != 1 {
		t.Fatal(got)
	}
	if got := fast.sub.Stats(); got.Dropped != 0 {
		t.Fatal(got)
	}
	done := make(chan struct{})
	go func() { m.shutdown(); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("shutdown did not interrupt slow peer")
	}
	if fast.counters.Snapshot().SentPackets != 3 {
		t.Fatal(fast.counters.Snapshot())
	}
}

type partialPeerConn struct{ net.Conn }

func (c partialPeerConn) Write(p []byte) (int, error) { return 2, nil }

func TestPeerShortWriteAndOfflineDropAreCounted(t *testing.T) {
	a, b := net.Pipe()
	defer b.Close()
	p := &remotePeer{tcp: true, conns: map[net.Conn]struct{}{partialPeerConn{a}: {}}}
	p.writeAll([]byte("SRC>APRS:>hello\r\n"))
	p.writeAll([]byte("SRC>APRS:>offline\r\n"))
	if got := p.counters.Snapshot(); got.SentPackets != 0 || got.SentBytes != 2 || got.SendErrors != 1 || got.DroppedPackets != 2 {
		t.Fatal(got)
	}
	if p.lastError != io.ErrShortWrite.Error() {
		t.Fatal(p.lastError)
	}
	_ = b.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := b.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Fatal(err)
	}
}

func TestConfiguredUDPPeerDoesNotImplyLiveness(t *testing.T) {
	m := &groupManager{name: "test", stop: make(chan struct{}), peers: []*remotePeer{{id: "UDP", udpAddr: &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 1234}}}}
	managersMu.Lock()
	previous := managers
	managers = []*groupManager{m}
	managersMu.Unlock()
	defer func() { managersMu.Lock(); managers = previous; managersMu.Unlock() }()
	info := List()[0]
	if info.State != "connectionless" || info.Connections != 0 || !info.LastRX.IsZero() || !info.LastTX.IsZero() {
		t.Fatal(info)
	}
}
