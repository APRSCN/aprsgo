package historydb

import (
	"testing"
	"time"
)

func TestDupeChecker(t *testing.T) {
	const window = 30 * time.Second
	d := NewDupeChecker(window)
	now := time.Unix(100, 0)
	d.now = func() time.Time { return now }

	if mustSeen(t, d, "A>B:>hi") {
		t.Error("first sighting should not be a duplicate")
	}
	if !mustSeen(t, d, "A>B:>hi") {
		t.Error("immediate repeat should be a duplicate")
	}
	if mustSeen(t, d, "A>B:>other") {
		t.Error("different packet should not be a duplicate")
	}

	now = now.Add(window - time.Nanosecond)
	if !mustSeen(t, d, "A>B:>hi") {
		t.Fatal("packet expired too early")
	}
	// A repeat immediately before expiry must not restart the window
	now = now.Add(time.Nanosecond)
	if mustSeen(t, d, "A>B:>hi") {
		t.Error("repeat after window should not be a duplicate")
	}
}

// The via path (and appended q-construct) must be ignored: the same source and
// information field relayed through different routes is one packet.
func TestDupeCheckerIgnoresPath(t *testing.T) {
	d := NewDupeChecker(time.Minute)

	if mustSeen(t, d, "CALL>APRS,WIDE1-1:>status") {
		t.Error("first sighting should not be a duplicate")
	}
	if !mustSeen(t, d, "CALL>APRS,qAO,IGATE:>status") {
		t.Error("same source+info via a different path should be a duplicate")
	}
	if !mustSeen(t, d, "CALL>APRS,DIGI1*,DIGI2*,qAR,X:>status") {
		t.Error("same source+info via yet another path should be a duplicate")
	}

	// A different source is not a duplicate even with the same info field.
	if mustSeen(t, d, "OTHER>APRS:>status") {
		t.Error("different source should not be a duplicate")
	}
	// A different info field is not a duplicate.
	if mustSeen(t, d, "CALL>APRS:>different") {
		t.Error("different info field should not be a duplicate")
	}
}

// Lightly corrupted copies (trailing spaces, high-bit, low and DEL bytes)
// of an already-seen packet must be recognised as duplicates.
func TestDupeCheckerVariants(t *testing.T) {
	cases := []struct {
		name  string
		first string
		dupe  string
	}{

		{"trailing space reversed", "C>AP:>hello   ", "C>AP:>hello"},
		{"high bit cleared", "C>AP:>caf\xe9", "C>AP:>caf\x69"},
		{"high bit to space", "C>AP:>caf\xe9", "C>AP:>caf "},
		{"low byte stripped", "C>AP:>ab\x01cd", "C>AP:>abcd"},
		{"low byte to space", "C>AP:>ab\x01cd", "C>AP:>ab cd"},
		{"del stripped", "C>AP:>ab\x7fcd", "C>AP:>abcd"},
		{"del to space", "C>AP:>ab\x7fcd", "C>AP:>ab cd"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := NewDupeChecker(time.Minute)
			if mustSeen(t, d, tc.first) {
				t.Fatalf("first sighting %q should not be a duplicate", tc.first)
			}
			if !mustSeen(t, d, tc.dupe) {
				t.Errorf("corrupted copy %q of %q should be a duplicate", tc.dupe, tc.first)
			}
		})
	}
}

// A packet with no information field separator falls back to whole-line
// matching and still suppresses exact repeats.
func TestDupeCheckerNoInfoField(t *testing.T) {
	d := NewDupeChecker(time.Minute)
	if mustSeen(t, d, "garbage-no-colon") {
		t.Error("first sighting should not be a duplicate")
	}
	if !mustSeen(t, d, "garbage-no-colon") {
		t.Error("exact repeat should be a duplicate")
	}
}

func TestDupeDestinationAndMangleDirection(t *testing.T) {
	d := NewDupeChecker(time.Minute)
	for _, packet := range []string{
		"CALL>DEST1:>hello", "CALL>DEST2:>hello", "CALL>DEST1:>hello ",
		"call>DEST1:>hello", "CALL>dest1:>hello", "CALL-1>DEST1:>hello",
	} {
		if mustSeen(t, d, packet) {
			t.Errorf("distinct packet suppressed: %q", packet)
		}
	}
	if !mustSeen(t, d, "CALL>DEST1-7,NEWPATH:>hello") {
		t.Fatal("destination SSID should be ignored")
	}
}

func mustSeen(t *testing.T, d *DupeChecker, packet string) bool {
	t.Helper()
	duplicate, err := d.Seen(packet)
	if err != nil {
		t.Fatal(err)
	}
	return duplicate
}
