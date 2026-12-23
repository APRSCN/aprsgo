package uplink

import (
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/APRSCN/aprsgo/internal/is2"
	pb "github.com/APRSCN/aprsgo/internal/is2/aprsis2"
	"github.com/APRSCN/aprsgo/internal/meta"
	"github.com/APRSCN/aprsutils"
	"github.com/APRSCN/aprsutils/client"
)

type binaryUplink struct {
	c          *client.Client
	group      *groupStatus
	call, pass string
	sendMu     sync.Mutex
	seq        uint32
	partial    []byte
	probes     is2.Probes
}

// Login negotiates an authenticated binary link and returns the software banner
// and server ID.
func (b *binaryUplink) Login(r io.Reader, w io.Writer) (string, string, error) {
	signature, err := is2.Read(r)
	if err != nil {
		return "", "", err
	}
	s := signature.ServerSignature
	if signature.Type != pb.IS2Message_SERVER_SIGNATURE || s == nil || !aprsutils.ValidateCallsign(s.Username) || strings.EqualFold(s.Username, b.call) {
		return "", "", fmt.Errorf("%w: invalid server signature", client.ErrLogin)
	}
	login := &pb.IS2Message{Type: pb.IS2Message_LOGIN_REQUEST, LoginRequest: &pb.IS2LoginRequest{
		Username: b.call, Password: b.pass, AppName: meta.ENName, AppVersion: meta.Version,
	}}
	if err := b.writeLogin(w, login); err != nil {
		return "", "", err
	}
	for {
		m, err := is2.Read(r)
		if err != nil {
			return "", "", err
		}
		if m.Type == pb.IS2Message_KEEPALIVE_PING {
			if p := m.KeepalivePing; p.GetPingType() == pb.IS2KeepalivePing_REQUEST {
				if err := b.writeLogin(w, is2.Ping(pb.IS2KeepalivePing_REPLY, p.RequestId, p.RequestData)); err != nil {
					return "", "", err
				}
			}
			continue
		}
		if m.Type != pb.IS2Message_LOGIN_REPLY || m.LoginReply.GetResult() != pb.IS2LoginReply_OK ||
			m.LoginReply.Verified < pb.VerificationStatus_WEAK || m.LoginReply.Verified > pb.VerificationStatus_STRONG {
			return "", "", client.ErrLogin
		}
		return s.AppName + " " + s.AppVersion, s.Username, nil
	}
}

func (b *binaryUplink) writeLogin(w io.Writer, m *pb.IS2Message) error {
	b.seq++
	m.Sequence = b.seq
	frame, err := is2.Marshal(m)
	if err != nil {
		return err
	}
	_, err = w.Write(frame)
	return err
}

func (b *binaryUplink) send(m *pb.IS2Message) error {
	b.sendMu.Lock()
	defer b.sendMu.Unlock()
	b.seq++
	m.Sequence = b.seq
	frame, err := is2.Marshal(m)
	if err != nil {
		return err
	}
	return b.c.SendFrame(frame, len(m.IsPacket))
}

// Ping sends a new timing probe and records its request ID.
func (b *binaryUplink) Ping() error {
	return b.send(is2.Ping(pb.IS2KeepalivePing_REQUEST, b.probes.Start(time.Now()), nil))
}

// PendingFrame returns the interrupted IS2 frame for a live upgrade.
func (b *binaryUplink) PendingFrame() []byte { return b.partial }

// Receive processes one frame and returns the packet count or a stream error.
func (b *binaryUplink) Receive(r io.Reader) (int, error) {
	m, partial, err := is2.ReadPartial(r)
	b.partial = partial
	if err != nil {
		return 0, err
	}
	switch m.Type {
	case pb.IS2Message_KEEPALIVE_PING:
		p := m.KeepalivePing
		switch p.GetPingType() {
		case pb.IS2KeepalivePing_REQUEST:
			return 0, b.send(is2.Ping(pb.IS2KeepalivePing_REPLY, p.RequestId, p.RequestData))
		case pb.IS2KeepalivePing_REPLY:
			b.probes.Reply(p.RequestId, time.Now())
		}
	case pb.IS2Message_IS_PACKET:
		ip, _, _ := net.SplitHostPort(b.c.RemoteAddr())
		for _, pkt := range m.IsPacket {
			if pkt.GetType() != pb.ISPacket_IS_PACKET {
				b.group.counters.AddReceivedErrors(1)
				counters.AddReceivedErrors(1)
				continue
			}
			receivePacket(b.group, string(pkt.IsPacketData), b.c.ServerID(), ip, pkt)
		}
		return len(m.IsPacket), nil
	}
	return 0, nil
}
