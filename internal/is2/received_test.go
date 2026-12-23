package is2

import (
	"errors"
	"math"
	"net/netip"
	"strconv"
	"testing"
	"time"

	pb "github.com/APRSCN/aprsgo/internal/is2/aprsis2"
	"google.golang.org/protobuf/proto"
)

func TestReceptionKeepsOnlyValidRecentHopsAndRedactsDownstream(t *testing.T) {
	var tracker Tracker
	now := time.Unix(1730000000, 0)
	pkt := Metadata("#is2-meta rx_frequency=144390000 rx_rssi_dbm=-105.3 rx_snr_db=12.5 rx_bitrate=1200")
	for i := 1; i <= 6; i++ {
		pkt.Received = append(pkt.Received, &pb.IS2Received{Username: "TEST", ServerId: "T" + strconv.Itoa(i), ClientAddr: []byte{192, 0, 2, byte(i)}})
	}
	pkt.Received = append(pkt.Received, nil, &pb.IS2Received{ServerId: "NONE", Username: "BAD", ClientAddr: []byte{0}}, &pb.IS2Received{ServerId: "T7", Username: "TEST", Verified: 99})
	original := proto.Clone(pkt)
	input := Reception{Packet: pkt, Address: netip.MustParseAddr("::ffff:192.0.2.10"), Verified: pb.VerificationStatus_STRONG}
	out, err := tracker.Record(Policy{Server: "T4"}, "N5CAL-1", "TEST>APRS:>payload", input, now)
	if err != nil || len(out.Received) != 5 || out.Received[0].ServerId != "T3" || out.Received[4].Username != "N5CAL-1" ||
		len(out.Received[4].ClientAddr) != 4 || out.Received[4].Verified != pb.VerificationStatus_STRONG ||
		out.GetRxSnrDb() != 12.5 || out.GetRxBitrate() != 1200 || out.ReceivedTime != uint64(now.UnixMilli()) {
		t.Fatalf("unexpected reception %v: %v", out, err)
	}
	totals := map[string]uint64{}
	tracker.Counters(totals)
	if totals["is2_received_loops"] != 1 || totals["is2_received_invalid"] != 3 || totals["is2_received_truncated"] != 2 {
		t.Fatalf("unexpected counters: %v", totals)
	}
	public := PublicPacket(out)
	for i, h := range public.Received {
		if len(h.ClientAddr) != 0 || len(out.Received[i].ClientAddr) == 0 {
			t.Fatalf("hop %d exposed or lost its address", i)
		}
	}
	if !proto.Equal(pkt, original) {
		t.Fatal("input was mutated")
	}
	out, err = tracker.Record(Policy{Server: "T8", NoAddress: true}, "USER", "TEST>APRS:>payload", input, now)
	if err != nil || len(out.Received[4].ClientAddr) != 0 || len(out.Received[3].ClientAddr) == 0 {
		t.Fatal("local address disabled incorrectly")
	}
	out, err = tracker.Record(Policy{Server: "T8", NoReceived: true}, "USER", "TEST>APRS:>payload", input, now)
	if err != nil || out.Received[4].ServerId != "T6" {
		t.Fatal("disabled receipt discarded earlier hops")
	}
}

func TestReceiptAgeAndInvalidMetadata(t *testing.T) {
	now := time.Unix(1730000000, 0)
	var tracker Tracker
	for _, test := range []struct {
		offset int
		want   error
	}{{-30001, ErrTooOld}, {-30000, nil}, {30000, nil}, {30001, ErrTooNew}} {
		input := Reception{Packet: &pb.ISPacket{ReceivedTime: uint64(now.UnixMilli() + int64(test.offset))}}
		if _, err := tracker.Record(Policy{DropByAge: true}, "", "", input, now); !errors.Is(err, test.want) {
			t.Errorf("offset %d: %v", test.offset, err)
		}
		if _, err := tracker.Record(Policy{}, "", "", input, now); err != nil {
			t.Fatal(err)
		}
	}
	packet := Metadata("#is2-meta rx_snr_db=NaN rx_rssi_dbm=+Inf rx_frequency=-1 rx_bitrate=not-a-number rx_modem=999999")
	if proto.Size(packet) != 0 {
		t.Fatalf("invalid values retained: %v", packet)
	}
	packet.OptionalRxSnrDb = &pb.ISPacket_RxSnrDb{RxSnrDb: float32(math.NaN())}
	out, err := tracker.Record(Policy{}, "", "", Reception{Packet: packet}, now)
	if err != nil || out.OptionalRxSnrDb != nil {
		t.Fatal("non-finite metadata retained")
	}
}
