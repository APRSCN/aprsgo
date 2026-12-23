package listener

import (
	"testing"

	"github.com/APRSCN/aprsgo/internal/pkg/historydb"
	"github.com/APRSCN/aprsutils/filter"
)

func TestMyRangeFallsBackToLoginHistory(t *testing.T) {
	old := historydb.Positions
	historydb.Positions = historydb.NewPositionHistory()
	t.Cleanup(func() { historydb.Positions = old })
	c := &clientSession{}
	snap := deliverState{callSign: "REJOIN-1", compiledFilter: filter.Compile("m/1")}
	p := parsePkt(t, "NEAR>APRS:!4903.50N/07201.75W-")
	if c.passesFilter(&snap, &p) {
		t.Fatal("m/ matched before position was known")
	}
	historydb.Positions.Update("REJOIN-1", p.Lat, p.Lon)
	if !c.passesFilter(&snap, &p) {
		t.Fatal("m/ failed to recover login's cached position")
	}
	snap.callSign = "REJOIN-2"
	if c.passesFilter(&snap, &p) {
		t.Fatal("another SSID borrowed the cached position")
	}
	snap.callSign = "REJOIN-1"
	snap.positionKnown, snap.position = true, filter.Position{Lat: 0, Lon: 0}
	if c.passesFilter(&snap, &p) {
		t.Fatal("history overrode the session's own position")
	}
}
