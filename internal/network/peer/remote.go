package peer

import (
	"net"
	"sync"
	"sync/atomic"

	"github.com/APRSCN/aprsgo/internal/metrics"

	"github.com/APRSCN/aprsgo/internal/dataplane"
)

// remotePeer is a configured remote peer.
type remotePeer struct {
	name string
	id   string
	tcp  bool // transport is TCP (otherwise UDP)

	// UDP transport: resolved datagram address.
	udpAddr  *net.UDPAddr
	link     peerLink
	warnings dataplane.ClockWarnings

	// TCP transport: dial target and the set of currently-open connections
	// (an outbound dialled connection and/or an accepted inbound one). Writes
	// go to every open connection; the dedup layer absorbs any duplication.
	tcpAddr        string
	ip             net.IP // resolved remote IP, for matching inbound TCP connections
	connsMu        sync.Mutex
	conns          map[net.Conn]struct{}
	sub            *dataplane.Subscription
	counters       metrics.Counters
	lastRX, lastTX atomic.Int64
	lastError      string // guarded by connsMu
	attempts       uint64 // guarded by connsMu
}

// addrString returns a human-readable address for status display.
func (p *remotePeer) addrString() string {
	if p.tcp {
		return p.tcpAddr
	}
	return p.udpAddr.String()
}

// remoteIP returns the peer's remote IP string for q-construct (IP->hex).
func (p *remotePeer) remoteIP() string {
	if p.tcp {
		if p.ip != nil {
			return p.ip.String()
		}
		return ""
	}
	return p.udpAddr.IP.String()
}
