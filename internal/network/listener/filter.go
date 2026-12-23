package listener

import (
	"github.com/APRSCN/aprsgo/internal/dataplane"
	"github.com/APRSCN/aprsgo/internal/pkg/historydb"
	"github.com/APRSCN/aprsutils/filter"
)

// ClientPosition returns the session location or the cached position of its
// login.
func (c *deliverState) ClientPosition() (filter.Position, bool) {
	if c.positionKnown {
		return c.position, true
	}
	return c.StationPosition(c.callSign)
}

// StationPosition returns an arbitrary station's last-known position.
func (c *deliverState) StationPosition(call string) (filter.Position, bool) {
	lat, lon, ok := historydb.Positions.Get(call)
	if !ok {
		return filter.Position{}, false
	}
	return filter.Position{Lat: lat, Lon: lon}, true
}

// KnownIGate reports whether the server has recently observed the given IGate.
func (c *deliverState) KnownIGate(call string) bool { return dataplane.Default.KnownIGate(call) }
