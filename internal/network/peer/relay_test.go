package peer

import (
	"net"
	"testing"
	"time"

	"github.com/APRSCN/aprsgo/internal/dataplane"
	"github.com/APRSCN/aprsutils/parser"
)

type recordingConn struct {
	net.Conn
	lines []string
}

func (c *recordingConn) SetWriteDeadline(time.Time) error { return nil }
func (c *recordingConn) Write(p []byte) (int, error) {
	c.lines = append(c.lines, string(p))
	return len(p), nil
}

func TestPeersOnlyRelayUniqueDownstreamTraffic(t *testing.T) {
	a, b := &recordingConn{}, &recordingConn{}
	m := &groupManager{peers: []*remotePeer{
		{id: "A", tcp: true, conns: map[net.Conn]struct{}{a: {}}},
		{id: "B", tcp: true, conns: map[net.Conn]struct{}{b: {}}},
	}}
	p := parser.Parsed{Raw: "SRC>APRS,qAR,IGATE:>test"}
	for _, origin := range []dataplane.Origin{{Kind: dataplane.Peer, Name: "A"}, {Kind: dataplane.Upstream}, {Kind: dataplane.Unknown}} {
		m.relay(dataplane.Item{Data: p, Origin: origin})
	}
	m.relay(dataplane.Item{Data: p, Origin: dataplane.Origin{Kind: dataplane.Downstream}, Dupe: true})
	if len(a.lines)+len(b.lines) != 0 {
		t.Fatal("peer/upstream/duplicate traffic crossed the relay boundary")
	}
	m.relay(dataplane.Item{Data: p, Origin: dataplane.Origin{Kind: dataplane.Downstream, Name: "uplink"}})
	if len(a.lines) != 1 || len(b.lines) != 1 || a.lines[0] != p.Raw+"\r\n" {
		t.Fatal("downstream traffic did not reach all peers")
	}
}

func (m *groupManager) relay(data dataplane.Item) {
	for _, p := range m.peers {
		m.relayPeer(p, data)
	}
}
