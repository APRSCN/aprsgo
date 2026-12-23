package dataplane

import (
	"errors"
	"testing"
	"time"

	"github.com/APRSCN/aprsgo/internal/pkg/historydb"
	"github.com/APRSCN/aprsutils/parser"
)

func TestCapacityRejectionDoesNotPublishOrUpdateHistory(t *testing.T) {
	b := NewBus(10)
	b.dupes = historydb.NewDupeCheckerWithCapacity(time.Minute, 1)
	ch, unsub := b.Subscribe()
	defer unsub()
	p, _ := parser.Parse("FIRST>APRS,qAR,OLDGATE:>reserved")
	if unique, err := b.Publish(p, Origin{Kind: Downstream}); !unique || err != nil {
		t.Fatal(unique, err)
	}
	<-ch
	p, _ = parser.Parse("NOSPACE>APRS,qAR,NEWGATE:!6013.69N/02450.97E&")
	if unique, err := b.Publish(p, Origin{Kind: Downstream}); unique || !errors.Is(err, historydb.ErrDupeCapacity) {
		t.Fatal(unique, err)
	}
	select {
	case <-ch:
		t.Fatal("capacity-rejected packet was published")
	default:
	}
	if b.KnownIGate("NEWGATE") {
		t.Fatal("rejected packet updated IGate cache")
	}
	if _, _, ok := historydb.Positions.Get("NOSPACE"); ok {
		t.Fatal("rejected packet updated position cache")
	}
	if s := b.Stats(); s.Duplicates != 0 {
		t.Fatal("capacity rejection counted as duplicate")
	}
}
