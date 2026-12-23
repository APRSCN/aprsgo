package historydb

import (
	"encoding/json"
	"testing"
	"time"
)

func TestRestartKeepsBinaryKeysAndOriginalExpiry(t *testing.T) {
	now := time.Now()
	makeCache := func() *DupeChecker {
		d := NewDupeChecker(30 * time.Second)
		d.now = func() time.Time { return now }
		return d
	}
	before := makeCache()
	const raw = "SRC>APRS,WIDE:>binary\xFF  "
	if mustSeen(t, before, raw) {
		t.Fatal("unexpected duplicate")
	}
	now = now.Add(10 * time.Second)
	if mustSeen(t, before, "SRC>APRS:>later") {
		t.Fatal("unexpected duplicate")
	}
	wire, err := json.Marshal(before.Snapshot())
	if err != nil {
		t.Fatal(err)
	}
	var keys []DupeKey
	if err = json.Unmarshal(wire, &keys); err != nil {
		t.Fatal(err)
	}
	keys = append(keys, DupeKey{Key: []byte("future"), At: now.Add(time.Hour).UnixNano()})
	now = now.Add(18 * time.Second)
	after := makeCache()
	after.Restore(keys)
	if after.Stats().Entries != before.Stats().Entries {
		t.Fatalf("restored entries: %+v", after.Stats())
	}
	for _, p := range []string{raw, "SRC>APRS-2:>binary\xFF", "SRC>APRS:>binary  ", "SRC>APRS:>later"} {
		if !mustSeen(t, after, p) {
			t.Errorf("missing key for %q", p)
		}
	}
	now = now.Add(2 * time.Second)
	if mustSeen(t, after, raw) || !mustSeen(t, after, "SRC>APRS:>later") {
		t.Fatal("the upgrade changed duplicate expiry times")
	}
}
