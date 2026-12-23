package historydb

import (
	"errors"
	"testing"
	"time"
)

func TestDupeCapacityPreservesLiveKeysAndAtomicVariants(t *testing.T) {
	d := NewDupeCheckerWithCapacity(time.Minute, 2)
	now := time.Now()
	d.now = func() time.Time { return now }
	if mustSeen(t, d, "A>B:>old") {
		t.Fatal("unexpected duplicate")
	}
	if dup, err := d.Seen("A>B:>new "); dup || !errors.Is(err, ErrDupeCapacity) {
		t.Fatalf("%v %v", dup, err)
	}
	if s := d.Stats(); s.Entries != 1 || s.Rejected != 1 {
		t.Fatal(s)
	}
	if !mustSeen(t, d, "A>B:>old") {
		t.Fatal("capacity pressure forgot live key")
	}
	if mustSeen(t, d, "A>B:>new") {
		t.Fatal("failed variant reservation poisoned a new key")
	}
	if _, err := d.Seen("A>B:>other"); !errors.Is(err, ErrDupeCapacity) {
		t.Fatal(err)
	}
	now = now.Add(time.Minute)
	if mustSeen(t, d, "A>B:>new ") {
		t.Fatal("expired key matched")
	}
	if !mustSeen(t, d, "A>B:>new") {
		t.Fatal("corruption variant was not reserved")
	}
	if s := d.Stats(); s.Entries != 2 || s.Expired != 2 || s.Evicted != 0 {
		t.Fatal(s)
	}
}
