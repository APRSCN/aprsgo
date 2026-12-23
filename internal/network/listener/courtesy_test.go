package listener

import (
	"testing"

	"github.com/APRSCN/aprsgo/internal/dataplane"
	"github.com/APRSCN/aprsgo/internal/pkg/historydb"
	"github.com/APRSCN/aprsutils/client"
	"github.com/APRSCN/aprsutils/filter"
	"github.com/APRSCN/aprsutils/parser"
)

func textPublication(p parser.Parsed) *dataplane.Item {
	return &dataplane.Item{Data: p, ClientLine: []byte(p.Raw + "\r\n")}
}

// parsePkt parses a raw packet for tests.
func parsePkt(t *testing.T, raw string) parser.Parsed {
	t.Helper()
	p, err := parser.Parse(raw, parser.WithDisableToCallsignValidate())
	if err != nil {
		t.Fatalf("parse %q: %v", raw, err)
	}
	return p
}

func TestCourtesyRequiresRealPositionAndIsConsumedBeforeFilter(t *testing.T) {
	c := &clientSession{courtesy: historydb.NewHeardList(),
		sendCh: make(chan *outputLine, 10)}
	c.courtesy.Add("REMOTE")
	snap := deliverState{compiledFilter: filter.Compile("t/p")}
	invalid := parser.Parsed{From: "REMOTE", PacketType: parser.TypePosition}
	_ = c.shouldDeliver(&snap, &invalid)
	if !c.courtesy.Heard("REMOTE") {
		t.Fatal("invalid position consumed courtesy")
	}
	pos := parsePkt(t, "REMOTE>APRS:!4903.50N/07201.75W-")
	if !c.shouldDeliver(&snap, &pos) {
		t.Fatal("first position not delivered")
	}
	if err := c.deliverPacket(&snap, textPublication(pos)); err != nil {
		t.Fatal(err)
	}
	if c.courtesy.Heard("REMOTE") {
		t.Fatal("filter match prevented courtesy reservation")
	}
	snap.compiledFilter = nil
	if c.shouldDeliver(&snap, &pos) {
		t.Fatal("courtesy was delivered twice")
	}
}

func TestHeardStationInternetNotice(t *testing.T) {
	c := &clientSession{heard: historydb.NewHeardList()}
	c.heard.Add("RFSTA-1")
	snap := deliverState{}
	for _, tc := range []struct {
		source, path string
		want         bool
	}{
		{"RFSTA-1", "TCPIP*,qAC,SERVER", true},
		{"RFSTA-2", "TCPIP*,qAC,SERVER", false},
		{"RFSTA-1", "DIGI*,qAR,IGATE", false},
	} {
		p := parsePkt(t, tc.source+">APRS,"+tc.path+":>online")
		if got := c.shouldDeliver(&snap, &p); got != tc.want {
			t.Errorf("%s %s: got %v", tc.source, tc.path, got)
		}
	}
}

// TestCourtesyPosition verifies that after a message addressed to the client is
// delivered, a single following position from the message's source is passed
// through even though no filter would match it, and only once.
func TestCourtesyPosition(t *testing.T) {
	c := &clientSession{
		callSign: "MYCALL",
		mode:     client.IGate,
		heard:    historydb.NewHeardList(),
		courtesy: historydb.NewHeardList(),
		sendCh:   make(chan *outputLine, 10),
		// no server and no compiled filter: passesFilter is always false, so
		// any delivery here is due to message routing / courtesy logic.
	}
	snap := deliverState{
		loggedIn:  true,
		connected: true,
		callSign:  "MYCALL",
		mode:      client.IGate,
	}

	// A message addressed to the client from REMOTE is delivered (message
	// routing) and records REMOTE as a courtesy candidate.
	msg := parsePkt(t, "REMOTE>APRS,TCPIP*,qAC,SERVER::MYCALL   :hello{1")
	if !c.shouldDeliver(&snap, &msg) {
		t.Fatal("message addressed to client should be delivered")
	}

	if err := c.deliverPacket(&snap, textPublication(msg)); err != nil {
		t.Fatal(err)
	}
	if c.msgRcpts.Load() != 0 {
		t.Fatal("queued message counted as delivered")
	}

	// REMOTE's next position is passed through even without a matching filter.
	pos := parsePkt(t, "REMOTE>APRS,TCPIP*,qAC,SERVER:!4903.50N/07201.75W-")
	if !c.shouldDeliver(&snap, &pos) {
		t.Fatal("courtesy position from message source should be delivered")
	}

	if err := c.deliverPacket(&snap, textPublication(pos)); err != nil {
		t.Fatal(err)
	}

	// The courtesy is one-shot: a second position is no longer forced through.
	if c.shouldDeliver(&snap, &pos) {
		t.Fatal("courtesy position should be delivered only once")
	}
}

// TestNoCourtesyWithoutMessage verifies a position from a station that has not
// messaged the client is not force-delivered (no filter, not a courtesy).
func TestNoCourtesyWithoutMessage(t *testing.T) {
	c := &clientSession{
		callSign: "MYCALL",
		mode:     client.IGate,
		heard:    historydb.NewHeardList(),
		courtesy: historydb.NewHeardList(),
		sendCh:   make(chan *outputLine, 10),
	}
	snap := deliverState{loggedIn: true, connected: true, callSign: "MYCALL", mode: client.IGate}

	pos := parsePkt(t, "STRANGER>APRS,TCPIP*,qAC,SERVER:!4903.50N/07201.75W-")
	if c.shouldDeliver(&snap, &pos) {
		t.Fatal("position from a non-correspondent must not be force-delivered")
	}
}
