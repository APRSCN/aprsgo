package dataplane

import (
	"testing"

	"github.com/APRSCN/aprsutils/parser"
)

func TestEntryIGateHistory(t *testing.T) {
	b := NewBus(10)
	if b.KnownIGate("IGATE") {
		t.Fatal("unknown IGate recognized")
	}
	b.Publish(parser.Parsed{Raw: "SRC>APRS,qAO,IGATE:>unknown", Path: []string{"qAO", "IGATE"}}, Origin{Kind: Peer})
	if b.KnownIGate("IGATE") {
		t.Fatal("qAO incorrectly established RF capability")
	}
	b.Publish(parser.Parsed{Raw: "SRC>APRS,qAR,IGATE:>known", Path: []string{"qAR", "IGATE"}}, Origin{Kind: Peer})
	if !b.KnownIGate("igate") {
		t.Fatal("qAR entry not remembered")
	}
	if s := b.IGateStats(); s.Entries != 1 || s.Capacity != 50000 {
		t.Fatalf("IGate cache bounds: %+v", s)
	}
}
