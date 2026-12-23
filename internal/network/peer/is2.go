package peer

import (
	"crypto/rand"
	"sync"
	"time"

	"github.com/APRSCN/aprsgo/internal/dataplane"
	"github.com/APRSCN/aprsgo/internal/infra/logger"
	"github.com/APRSCN/aprsgo/internal/is2"
	pb "github.com/APRSCN/aprsgo/internal/is2/aprsis2"
	"github.com/APRSCN/aprsgo/internal/meta"
	"go.uber.org/zap"
)

var peerSoftware = meta.ENName + "/" + meta.Version

const (
	proposalInterval = 30 * time.Second
	pingInterval     = 20 * time.Second
	fallbackInterval = 5 * time.Minute
)

// A proposal confirms the outbound direction only. Keep negotiation,
// numbering and socket writes ordered independently for each neighbour
type peerLink struct {
	ready                         chan struct{}
	mu                            sync.Mutex
	active, proposeSoon           bool
	software, token               string
	proposed, lastPing, lastReply time.Time
	probes                        is2.Probes
	tx                            uint32
	frames                        is2.Sequence
}

func (p *remotePeer) describe(info *Info, now time.Time) {
	p.link.mu.Lock()
	defer p.link.mu.Unlock()
	if p.link.active {
		info.Link, info.Software = "is2", p.link.software
		info.Verified = int(pb.VerificationStatus_STRONG)
		info.RTT = p.link.probes.Stats(now)
		counts := p.link.frames.Stats(now)
		info.Frames = &counts
	}
}

func (m *groupManager) sendControl(p *remotePeer, kind, token string, now time.Time) {
	d, err := m.keys.Line(kind, m.serverID, peerSoftware, token, now)
	if err != nil {
		p.recordError(err)
		return
	}
	m.sendDatagram(p, d, 0)
}

func (m *groupManager) control(p *remotePeer, line string, now time.Time) {
	c, err := m.keys.ParseControl(line, p.id, now)
	if err != nil {
		p.counters.AddReceivedErrors(1)
		logger.L.Debug("IS2 UDP peer negotiation", zap.String("peer", p.id), zap.Error(err))
		return
	}
	l := &p.link
	l.mu.Lock()
	defer l.mu.Unlock()
	p.lastRX.Store(now.UnixNano())
	if c.Kind == "hello" {
		m.sendControl(p, "ok", c.Token, now)
		l.proposeSoon = !l.active
		return
	}
	if l.token == "" || c.Token != l.token || now.Sub(l.proposed) >= proposalInterval {
		logger.L.Debug("IS2 UDP peer 'ok' packet: challenge mismatch", zap.String("peer", p.id))
		return
	}
	l.active, l.proposeSoon, l.token = true, false, ""
	if l.ready != nil {
		close(l.ready)
		l.ready = nil
	}
	l.software, l.lastReply = c.Software, now
	logger.L.Info("IS2 UDP peer mode enabled, v=2, peer software "+c.Software, zap.String("peer", p.id))
	m.ping(p, now)
}

func (m *groupManager) maintain(p *remotePeer, now time.Time) {
	l := &p.link
	l.mu.Lock()
	defer l.mu.Unlock()
	l.frames.Expire(now)
	if l.active && now.Sub(l.lastReply) > fallbackInterval {
		logger.L.Warn("IS2 UDP peer stopped answering pings, resuming plain UDP", zap.String("peer", p.id))
		l.active = false
		l.proposeSoon = true
	}
	if l.active {
		if now.Sub(l.lastPing) >= pingInterval {
			m.ping(p, now)
		}
		return
	}
	if l.proposeSoon || now.Sub(l.proposed) >= proposalInterval {
		if l.proposeSoon {
			l.ready = make(chan struct{})
		}
		l.proposed, l.proposeSoon, l.token = now, false, rand.Text()
		m.sendControl(p, "hello", l.token, now)
	}
}

func (m *groupManager) ping(p *remotePeer, now time.Time) {
	p.link.lastPing = now
	m.sendFrame(p, is2.Ping(pb.IS2KeepalivePing_REQUEST, p.link.probes.Start(now), nil), now)
}

// sendFrame runs with the link locked, so that sequence numbers follow
// actual sends even when a ping races a data frame
func (m *groupManager) sendFrame(p *remotePeer, msg *pb.IS2Message, now time.Time) {
	msg.Sequence = p.link.tx
	d, err := m.keys.Sign(msg, now)
	packets := uint64(len(msg.IsPacket))
	if err != nil {
		p.recordDatagram(0, err, packets)
		return
	}
	if m.sendDatagram(p, d, packets) {
		p.link.frames.Sent()
		p.link.tx++
	}
}

func (p *remotePeer) acceptPlain() bool {
	p.link.mu.Lock()
	defer p.link.mu.Unlock()
	if p.link.active {
		p.link.frames.Rejected()
		p.counters.AddReceivedErrors(1)
		return false
	}
	return true
}

func (m *groupManager) receiveFrame(p *remotePeer, data []byte, now time.Time) {
	msg, err := m.keys.Verify(data, now)
	l := &p.link
	l.mu.Lock()
	if err != nil {
		l.frames.Rejected()
		l.mu.Unlock()
		p.counters.AddReceivedErrors(1)
		return
	}
	p.lastRX.Store(now.UnixNano())
	l.frames.Receive(msg.Sequence, now)
	if msg.Type == pb.IS2Message_KEEPALIVE_PING && msg.KeepalivePing != nil {
		ping := msg.KeepalivePing
		switch ping.PingType {
		case pb.IS2KeepalivePing_REQUEST:
			m.sendFrame(p, is2.Ping(pb.IS2KeepalivePing_REPLY, ping.RequestId, ping.RequestData), now)
		case pb.IS2KeepalivePing_REPLY:
			if l.probes.Reply(ping.RequestId, now) {
				l.lastReply = now
			}
		}
	}
	l.mu.Unlock()
	if msg.Type != pb.IS2Message_IS_PACKET {
		return
	}
	for _, packet := range msg.IsPacket {
		if packet.GetType() != pb.ISPacket_IS_PACKET {
			p.counters.AddReceivedErrors(1)
			continue
		}
		m.injectPacket(string(packet.IsPacketData), p, packet)
	}
}

// A peer can complete its half of the handshake and start reading binary
// frames just before the acknowledgement reaches our receive loop. Give
// this one transition a bounded grace period on its own output worker
func (m *groupManager) batchFrame(p *remotePeer, item *dataplane.Item) bool {
	l := &p.link
	l.mu.Lock()
	if l.ready != nil && time.Since(l.proposed) < 10*time.Millisecond {
		ready := l.ready
		l.mu.Unlock()
		select {
		case <-m.stop:
			return true
		case <-ready:
		case <-time.After(10 * time.Millisecond):
		}
		l.mu.Lock()
	}
	defer l.mu.Unlock()
	if !l.active {
		return false
	}
	send := func(msg *pb.IS2Message) error {
		m.sendFrame(p, msg, time.Now())
		return nil
	}
	var batch is2.Batch
	for remaining := min(20, 1+len(p.sub.Items())); remaining > 0; remaining-- {
		if item.RelayToServer() {
			_ = batch.Add(item.Packet, send)
		}
		if remaining > 1 {
			var ok bool
			item, ok = <-p.sub.Items()
			if !ok {
				break
			}
		}
	}
	_ = batch.Flush(send)
	return true
}
