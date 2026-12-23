package dataplane

import (
	"fmt"
	"sync"
	"testing"

	"github.com/APRSCN/aprsutils/parser"
)

func TestDedupAcrossConcurrentOrigins(t *testing.T) {
	b := NewBus(128)
	ch, unsubscribe := b.Subscribe()
	defer unsubscribe()
	var wg sync.WaitGroup
	for i := range 100 {
		wg.Go(func() {
			p, err := parser.Parse(fmt.Sprintf("SRC>APRS,qAR,IGATE%d:>same packet", i))
			if err != nil {
				t.Error(err)
				return
			}
			kind := []SourceKind{Downstream, Upstream, Peer}[i%3]
			b.Publish(p, Origin{Kind: kind, Name: fmt.Sprint(i)})
		})
	}
	wg.Wait()
	unique, dupes := 0, 0
	for range 100 {
		item := <-ch
		want := item.Data.Raw + "\r\n"
		if item.Dupe {
			dupes++
			want = "dup\t" + want
		} else {
			unique++
		}
		if string(item.ClientLine) != want || string(item.Packet.IsPacketData) != item.Data.Raw {
			t.Fatalf("text %q, binary %q, want raw %q", item.ClientLine, item.Packet.IsPacketData, item.Data.Raw)
		}
	}
	if unique != 1 || dupes != 99 {
		t.Fatalf("unique = %d, duplicate = %d", unique, dupes)
	}
}

func TestTypedForwardingBoundary(t *testing.T) {
	for _, kind := range []SourceKind{Unknown, Downstream, Upstream, Peer} {
		for _, name := range []string{"uplink", "peer:SRV1", "ordinary"} {
			for _, dupe := range []bool{false, true} {
				item := Item{Origin: Origin{Kind: kind, Name: name}, Dupe: dupe}
				if got, want := item.RelayToServer(), kind == Downstream && !dupe; got != want {
					t.Errorf("%+v: relay = %v", item, got)
				}
			}
		}
	}
	a, b := ClientOrigin("TEST"), ClientOrigin("TEST")
	if a.Session == 0 || a.Session == b.Session {
		t.Fatal("connections need distinct echo-suppression identities")
	}
}
