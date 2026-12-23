package uplink

import (
	"errors"
	"net/netip"
	"time"

	"github.com/APRSCN/aprsgo/internal/dataplane"
	"github.com/APRSCN/aprsgo/internal/is2"
	pb "github.com/APRSCN/aprsgo/internal/is2/aprsis2"
	"github.com/APRSCN/aprsgo/internal/metrics"
	"github.com/APRSCN/aprsutils/client"
	"github.com/APRSCN/aprsutils/qConstruct"
)

// recvHandler is the packet handler of uplink
func recvHandler(packet, serverID, remoteIP string) {
	recvGroupPacket(nil, packet, serverID, remoteIP)
}

func recvGroupPacket(g *groupStatus, packet, serverID, remoteIP string) {
	receivePacket(g, packet, serverID, remoteIP, nil)
}

func receivePacket(g *groupStatus, packet, serverID, remoteIP string, metadata *pb.ISPacket) {
	update := func(f func(*metrics.Counters)) {
		f(counters)
		if g != nil {
			f(&g.counters)
		}
	}
	update(func(s *metrics.Counters) { s.AddReceivedPackets(1) })
	var secure bool
	if g != nil {
		g.mu.Lock()
		g.lastRX = time.Now()
		secure = g.target.secure
		g.mu.Unlock()
	}

	parsed, err := dataplane.Prepare(packet, qConstruct.QConfig{
		ClientLogin: serverID, RemoteIP: remoteIP, IsVerified: true, ConnectionType: qConstruct.ConnectionOutboundServer,
	})
	if err != nil {
		if errors.Is(err, dataplane.ErrQDrop) {
			update(func(s *metrics.Counters) { s.AddReceivedQDrop(1) })
		} else {
			update(func(s *metrics.Counters) { s.AddReceivedErrors(1) })
		}
		return
	}

	addr, _ := netip.ParseAddr(remoteIP)
	rx := is2.Reception{Address: addr, Packet: metadata, Verified: pb.VerificationStatus_WEAK}
	if g != nil {
		rx.ClockWarning = g.warnings.For(serverID)
		if secure {
			rx.Verified = pb.VerificationStatus_STRONG
		}
	}
	unique, err := dataplane.Default.PublishReceived(parsed, dataplane.Origin{Kind: dataplane.Upstream, Name: serverID}, rx)
	if err != nil {
		update(func(s *metrics.Counters) { s.AddReceivedErrors(1) })
		return
	}
	if !unique {
		update(func(s *metrics.Counters) { s.AddReceivedDups(1) })
		return
	}
	SetLast(time.Now())
}

// sendHandler relays the distribution stream to one uplink client for the
// lifetime of that link.
func sendHandler(c *client.Client, dataCh <-chan *dataplane.Item, g *groupStatus) {
	defer c.Close()
	g.mu.Lock()
	binary := g.binary
	sctp := g.target.protocol == "sctp"
	g.mu.Unlock()
	if binary != nil {
		sendBinary(binary, dataCh, g)
		return
	}
	for first := range dataCh {
		if first.Barrier != nil {
			first.Barrier()
			continue
		}
		if !first.RelayToServer() {
			continue
		}
		var barrier func()
		var batch [48]string
		batch[0] = first.Data.Raw
		count, size := 1, len(first.Data.Raw)+2
		// Coalesce complete lines. SCTP charges memory per message, even for
		// a single short packet. A short deadline also flushes sparse feeds.
		var flush <-chan time.Time
		if sctp {
			flush = time.After(2 * time.Millisecond)
		}
	collect:
		for count < len(batch) && size < 3584 {
			if !sctp && len(dataCh) == 0 {
				break
			}
			select {
			case <-flush:
				break collect
			case data, ok := <-dataCh:
				if !ok {
					break collect
				}
				if data.Barrier != nil {
					barrier = data.Barrier
					break collect
				}
				if data.RelayToServer() {
					batch[count] = data.Data.Raw
					count++
					size += len(data.Data.Raw) + 2
				}
			}
		}
		n := uint64(count)
		if err := c.SendPackets(batch[:count]); err != nil {
			counters.AddSendErrors(1)
			counters.AddDroppedPackets(n)
			g.counters.AddSendErrors(1)
			g.counters.AddDroppedPackets(n)
			g.setState("disconnected", err)
			return
		}
		counters.AddSentPackets(n)
		g.counters.AddSentPackets(n)
		if barrier != nil {
			barrier()
		}
	}
}

func sendBinary(link *binaryUplink, ch <-chan *dataplane.Item, g *groupStatus) {
	var batch is2.Batch
	send := func(m *pb.IS2Message) error {
		n := uint64(len(m.IsPacket))
		if err := link.send(m); err != nil {
			counters.AddSendErrors(1)
			counters.AddDroppedPackets(n)
			g.counters.AddSendErrors(1)
			g.counters.AddDroppedPackets(n)
			g.setState("disconnected", err)
			return err
		}
		counters.AddSentPackets(n)
		g.counters.AddSentPackets(n)
		return nil
	}
	for item := range ch {
		if item.Barrier != nil {
			if err := batch.Flush(send); err != nil {
				return
			}
			item.Barrier()
			continue
		}
		if item.RelayToServer() {
			if err := batch.Add(item.Packet, send); err != nil {
				return
			}
		}
		if len(ch) == 0 {
			if err := batch.Flush(send); err != nil {
				return
			}
		}
	}
}
