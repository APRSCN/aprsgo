package is2

import (
	"errors"
	"net/netip"
	"strings"
	"sync/atomic"
	"time"

	pb "github.com/APRSCN/aprsgo/internal/is2/aprsis2"
)

var (
	// ErrTooOld marks a receipt older than the accepted transit window.
	ErrTooOld = errors.New("IS2 packet too old")
	// ErrTooNew marks a receipt too far ahead of the local clock.
	ErrTooNew = errors.New("IS2 packet too far in the future")
)

// Reception identifies the actual input link. Packet is untrusted metadata,
// independent of the validated and rewritten APRS line.
type Reception struct {
	ClockWarning func(direction string, seconds float64, drop bool)
	Packet       *pb.ISPacket
	Address      netip.Addr
	Verified     pb.VerificationStatus
}

// Policy controls the receipt added by this server and age enforcement.
type Policy struct {
	Server     string
	NoReceived bool
	NoAddress  bool
	DropByAge  bool
}

// Tracker counts malformed hops and timing anomalies before deduplication.
type Tracker struct {
	invalid, loops, truncated, old, future atomic.Uint64
}

// Counters adds receipt totals to an independently owned status sample.
func (t *Tracker) Counters(dst map[string]uint64) {
	dst["is2_received_invalid"] = t.invalid.Load()
	dst["is2_received_truncated"] = t.truncated.Load()
	dst["is2_received_loops"] = t.loops.Load()
	dst["is2_received_too_old"] = t.old.Load()
	dst["is2_received_too_new"] = t.future.Load()
}

// Record retains the latest five valid hops and never mutates the input.
func (t *Tracker) Record(policy Policy, user, raw string, rx Reception, now time.Time) (*pb.ISPacket, error) {
	seq := rx.Packet.GetReceivedTime()
	stamp := uint64(now.UnixMilli())
	const limit = uint64(30 * time.Second / time.Millisecond)
	switch {
	case seq == 0:
		seq = stamp
	case seq > stamp && seq-stamp > limit:
		t.future.Add(1)
		if rx.ClockWarning != nil {
			rx.ClockWarning("future", float64(seq-stamp)/1000, policy.DropByAge)
		}
		if policy.DropByAge {
			return nil, ErrTooNew
		}
	case seq < stamp && stamp-seq > limit:
		t.old.Add(1)
		if rx.ClockWarning != nil {
			rx.ClockWarning("past", float64(stamp-seq)/1000, policy.DropByAge)
		}
		if policy.DropByAge {
			return nil, ErrTooOld
		}
	}
	out := &pb.ISPacket{Type: pb.ISPacket_IS_PACKET, IsPacketData: []byte(raw), ReceivedTime: seq}
	copyRadio(out, rx.Packet)
	const maxHops = 5
	var tail [maxHops]*pb.IS2Received
	n := 0
	loop := false
	for _, h := range rx.Packet.GetReceived() {
		if h == nil || !validID(h.ServerId) || !validID(h.Username) || h.Verified < 0 || h.Verified > pb.VerificationStatus_STRONG ||
			(len(h.ClientAddr) != 0 && len(h.ClientAddr) != 4 && len(h.ClientAddr) != 16) {
			t.invalid.Add(1)
			continue
		}
		if strings.EqualFold(h.ServerId, policy.Server) {
			loop = true
		}
		tail[n%maxHops] = h
		n++
	}
	if loop {
		t.loops.Add(1)
	}
	if !policy.NoReceived && validID(policy.Server) && validID(user) {
		own := &pb.IS2Received{ServerId: policy.Server, Username: user, Verified: rx.Verified}
		if !policy.NoAddress && rx.Address.IsValid() {
			own.ClientAddr = rx.Address.Unmap().AsSlice()
		}
		tail[n%maxHops] = own
		n++
	}
	if n > maxHops {
		t.truncated.Add(uint64(n - maxHops))
	}
	out.Received = make([]*pb.IS2Received, 0, min(n, maxHops))
	for i := max(n-maxHops, 0); i < n; i++ {
		out.Received = append(out.Received, tail[i%maxHops])
	}
	return out, nil
}

func validID(s string) bool {
	if len(s) == 0 || len(s) > 9 {
		return false
	}
	for i := range len(s) {
		if s[i] < 33 || s[i] > 126 {
			return false
		}
	}
	return true
}

// PublicPacket removes addresses from every hop for downstream connections.
// Constructing a new packet also avoids copying unknown private fields.
func PublicPacket(p *pb.ISPacket) *pb.ISPacket {
	out := &pb.ISPacket{Type: p.Type, IsPacketData: p.IsPacketData, ReceivedTime: p.ReceivedTime}
	copyRadio(out, p)
	out.Received = make([]*pb.IS2Received, len(p.Received))
	for i, h := range p.Received {
		out.Received[i] = &pb.IS2Received{ServerId: h.ServerId, Username: h.Username, Verified: h.Verified}
	}
	return out
}
