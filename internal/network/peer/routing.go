package peer

import (
	"errors"
	"io"
	"net/netip"
	"time"

	"github.com/APRSCN/aprsgo/internal/dataplane"
	"github.com/APRSCN/aprsgo/internal/is2"
	pb "github.com/APRSCN/aprsgo/internal/is2/aprsis2"
	"github.com/APRSCN/aprsutils/qConstruct"
)

// injectFromPeer q-processes and injects a single packet received from a peer.
func (m *groupManager) injectFromPeer(packet string, src *remotePeer) {
	m.injectPacket(packet, src, nil)
}

func (m *groupManager) injectPacket(packet string, src *remotePeer, metadata *pb.ISPacket) {
	src.counters.AddReceivedPackets(1)
	parsed, err := dataplane.Prepare(packet, qConstruct.QConfig{
		ClientLogin: src.id, ConnectionType: qConstruct.ConnectionCorePeer,
		IsVerified: true, RemoteIP: src.remoteIP(),
	})
	if err != nil {
		if errors.Is(err, dataplane.ErrQDrop) {
			src.counters.AddReceivedQDrop(1)
		} else {
			src.counters.AddReceivedErrors(1)
		}
		return
	}
	addr, _ := netip.ParseAddr(src.remoteIP())
	rx := is2.Reception{Address: addr, Packet: metadata, Verified: pb.VerificationStatus_WEAK, ClockWarning: src.warnings.For(src.id)}
	if metadata != nil {
		rx.Verified = pb.VerificationStatus_STRONG
	}
	if unique, err := dataplane.Default.PublishReceived(parsed, dataplane.Origin{Kind: dataplane.Peer, Name: src.id}, rx); err != nil {
		src.counters.AddReceivedErrors(1)
	} else if !unique {
		src.counters.AddReceivedDups(1)
	}
}

// sendLoop relays stream packets to all peers, honouring loop-prevention rules.
func (m *groupManager) sendLoop(p *remotePeer) {
	defer m.wg.Done()
	// Limit bursts on connectionless links. A small APRS packet still takes a
	// kernel datagram buffer, and a busy peer may drain it only once per tick
	var window time.Time
	var sent int
	for {
		select {
		case <-m.stop:
			return
		case data, ok := <-p.sub.Items():
			if !ok {
				return
			}
			if !p.tcp {
				if sent == 0 || time.Since(window) >= time.Millisecond {
					window, sent = time.Now(), 0
				} else if sent >= 24 {
					select {
					case <-m.stop:
						return
					case <-time.After(time.Until(window.Add(time.Millisecond))):
					}
					window, sent = time.Now(), 0
				}
				sent++
				if m.keys.Enabled() && m.batchFrame(p, data) {
					continue
				}
			}
			m.relayPeer(p, *data)
		}
	}
}

func (m *groupManager) relayPeer(p *remotePeer, data dataplane.Item) {
	if !data.RelayToServer() {
		return
	}
	if p.tcp {
		p.writeAll([]byte(data.Data.Raw + "\r\n"))
		return
	}
	// UDP preserves packet boundaries without a stream line terminator.
	p.link.mu.Lock()
	defer p.link.mu.Unlock()
	if p.link.active {
		m.sendFrame(p, &pb.IS2Message{Type: pb.IS2Message_IS_PACKET, IsPacket: []*pb.ISPacket{data.Packet}}, time.Now())
		return
	}
	m.sendDatagram(p, []byte(data.Data.Raw), 1)
}

func (m *groupManager) sendDatagram(p *remotePeer, raw []byte, packets uint64) bool {
	m.udpWriteMu.Lock()
	err := m.udpConn.SetWriteDeadline(time.Now().Add(time.Second))
	var n int
	if err == nil {
		n, err = m.udpConn.WriteToUDP(raw, p.udpAddr)
		if err == nil && n != len(raw) {
			err = io.ErrShortWrite
		}
	}
	m.udpWriteMu.Unlock()
	p.recordDatagram(n, err, packets)
	return err == nil
}
