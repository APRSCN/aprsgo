package is2

import (
	"bytes"
	"errors"
	"io"
	"testing"
	"time"

	pb "github.com/APRSCN/aprsgo/internal/is2/aprsis2"
	"google.golang.org/protobuf/proto"
)

func TestFrameBoundariesAndInterruptedReads(t *testing.T) {
	original := Ping(pb.IS2KeepalivePing_REQUEST, 7, []byte{STX, 0, ETX, '\r', '\n', 255})
	data, err := Marshal(original)
	if err != nil {
		t.Fatal(err)
	}
	for n := 0; n < len(data); n++ {
		_, prefix, err := ReadPartial(bytes.NewReader(data[:n]))
		if !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) || !bytes.Equal(prefix, data[:n]) {
			t.Fatalf("cut %d, prefix %x: %v", n, prefix, err)
		}
		in := io.MultiReader(bytes.NewReader(prefix), bytes.NewReader(data[n:]), bytes.NewReader(data))
		for i := 0; i < 2; i++ {
			got, err := Read(in)
			if err != nil || !proto.Equal(got, original) {
				t.Fatalf("cut %d, frame %d: %v", n, i, err)
			}
		}
	}
	for _, offset := range []int{0, 1, len(data) - 1} {
		bad := bytes.Clone(data)
		bad[offset] ^= 1
		if _, err := Read(bytes.NewReader(bad)); !errors.Is(err, ErrFrame) {
			t.Fatalf("delimiter %d: %v", offset, err)
		}
	}
	if _, err := Marshal(Ping(pb.IS2KeepalivePing_REQUEST, 1, make([]byte, MaxFrame))); !errors.Is(err, ErrFrame) {
		t.Fatal(err)
	}
	if _, err := Read(bytes.NewReader([]byte{STX, 0, 255, 255})); !errors.Is(err, ErrFrame) {
		t.Fatal(err)
	}
}

func TestBatchSizeAndIdleFlush(t *testing.T) {
	var b Batch
	got := 0
	send := func(m *pb.IS2Message) error {
		if len(m.IsPacket) > 20 || len(m.IsPacket) == 0 || proto.Size(m) > 1220 {
			t.Fatalf("batch size %d/%d", len(m.IsPacket), proto.Size(m))
		}
		for _, p := range m.IsPacket {
			if int(p.IsPacketData[0]) != got {
				t.Fatalf("expected %d", got)
			}
			got++
		}
		return nil
	}
	for i := range 91 {
		raw := make([]byte, 8)
		if i > 53 {
			raw = make([]byte, 500)
		}
		raw[0] = byte(i)
		if err := b.Add(&pb.ISPacket{Type: pb.ISPacket_IS_PACKET, IsPacketData: raw}, send); err != nil {
			t.Fatal(err)
		}
	}
	if err := b.Flush(send); err != nil || got != 91 {
		t.Fatalf("sent %d packets: %v", got, err)
	}
	if err := b.Flush(send); err != nil || got != 91 {
		t.Fatal("batch replayed")
	}
}

func TestProbeReplyOnceAndExpires(t *testing.T) {
	now := time.Unix(1234, 0)
	var p Probes
	first := p.Start(now)
	second := p.Start(now)
	if p.Reply(first, now) || p.Reply(second, now.Add(-time.Millisecond)) {
		t.Fatal("stale response accepted")
	}
	if !p.Reply(second, now.Add(12*time.Millisecond)) || p.Reply(second, now.Add(time.Second)) {
		t.Fatal("expected one matching reply")
	}
	r := p.Stats(now.Add(time.Second))
	if r == nil || r.Samples != 1 || r.Peak != 12 || r.Mean != 12 {
		t.Fatalf("RTT sample: %+v", r)
	}
	if p.Stats(now.Add(61*time.Second)) != nil {
		t.Fatal("expired RTT retained")
	}
}

func FuzzFrameDecoder(f *testing.F) {
	good, _ := Marshal(Ping(pb.IS2KeepalivePing_REQUEST, 1, []byte("test")))
	f.Add(good)
	f.Add([]byte{STX, 0, 0, 4, 8, 6, 16, 42, ETX})
	f.Add([]byte{STX, 0, 255, 255})
	f.Fuzz(func(t *testing.T, b []byte) {
		in := bytes.NewReader(b)
		_, prefix, err := ReadPartial(in)
		consumed := len(b) - in.Len()
		if consumed > MaxFrame || len(prefix) > consumed || !bytes.HasPrefix(b, prefix) {
			t.Fatal("frame boundary lost")
		}
		if err == nil && (consumed < overhead+minBody || b[0] != STX || b[consumed-1] != ETX) {
			t.Fatal("invalid framing accepted")
		}
	})
}
