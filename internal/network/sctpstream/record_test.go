package sctpstream

import (
	"bytes"
	"errors"
	"testing"

	"github.com/APRSCN/aprsgo/internal/is2"
	pb "github.com/APRSCN/aprsgo/internal/is2/aprsis2"
)

func TestSCTPRecordKeepsCompleteUnitsOnly(t *testing.T) {
	frame, err := is2.Marshal(is2.Ping(pb.IS2KeepalivePing_REQUEST, 8, []byte{'\r', '\n', 2, 3}))
	if err != nil {
		t.Fatal(err)
	}
	line := []byte("SRC>APRS:>one\r\n")
	combined := append(bytes.Clone(line), frame...)
	for i := 0; i < len(frame); i++ {
		if n, err := completeRecord(combined[:len(line)+i]); err != nil || n != len(line) {
			t.Fatalf("frame prefix %d retained: %d %v", i, n, err)
		}
	}
	got, err := completeRecord(append(bytes.Clone(combined), frame...))
	if err != nil || got != len(combined)+len(frame) {
		t.Fatalf("missing units: %d %v", got, err)
	}
	if n, err := completeRecord([]byte("A>B:>line\r\nNEVER>JOIN:")); n != 11 || err != nil {
		t.Fatalf("partial line: %d %v", n, err)
	}
	frame[len(frame)-1] = 0
	if _, err := completeRecord(frame); !errors.Is(err, is2.ErrFrame) {
		t.Fatalf("invalid ending: %v", err)
	}
}
