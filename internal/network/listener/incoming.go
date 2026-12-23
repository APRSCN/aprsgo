package listener

import (
	"errors"
	"strings"

	"github.com/APRSCN/aprsgo/internal/dataplane"
	"github.com/APRSCN/aprsgo/internal/is2"
	"github.com/APRSCN/aprsgo/internal/metrics"
	"github.com/APRSCN/aprsgo/internal/security"
	"github.com/APRSCN/aprsutils/filter"
	"github.com/APRSCN/aprsutils/parser"
	"github.com/APRSCN/aprsutils/qConstruct"
)

func (s *tcpServer) handleAPRSData(c *clientSession, packet string) {
	c.mu.Lock()
	defer c.mu.Unlock()

	// Dupefeed ports are receive-only: clients there never inject traffic.
	if c.dupefeed || !c.loggedIn {
		return
	}

	// Local unverified input never relays, regardless of transit policy.
	if !c.verified {
		// An unverified listener may set its own m/ centre without publishing
		// a packet or affecting shared station history.
		if p, err := dataplane.Validate(packet); err == nil {
			if strings.EqualFold(p.Addressee, "SERVER") {
				c.handleServerMessage(p)
				return
			}
			c.updateOwnPosition(p)
		}
		if security.DisallowUnverified() {
			c.updateCounters(func(st *metrics.Counters) { st.AddReceivedErrors(1) })
			return
		}
		if !c.binary.Load() {
			_ = c.Send("# invalid login")
		}
		return
	}

	connectionType := qConstruct.ConnectionVerified
	if c.listenerConfig != nil && c.listenerConfig.Type == "clientonly" {
		connectionType = qConstruct.ConnectionVerifiedClientOnly
	}
	parsed, err := dataplane.Prepare(packet, qConstruct.QConfig{
		ClientLogin: c.callSign, ConnectionType: connectionType, IsVerified: true,
	})
	if errors.Is(err, dataplane.ErrServerMessage) {
		c.handleServerMessage(parsed)
		return
	}
	if err != nil {
		if errors.Is(err, dataplane.ErrQDrop) {
			c.updateCounters(func(st *metrics.Counters) { st.AddReceivedQDrop(1) })
		} else {
			c.updateCounters(func(st *metrics.Counters) { st.AddReceivedErrors(1) })
		}
		return
	}

	origin := c.origin
	origin.Name = c.callSign
	rx := is2.Reception{ClockWarning: c.warnings.For(c.callSign), Address: c.remote, Verified: c.verification, Packet: c.metadata}
	if unique, err := dataplane.Default.PublishReceived(parsed, origin, rx); err != nil {
		c.updateCounters(func(st *metrics.Counters) { st.AddReceivedErrors(1) })
		return
	} else if !unique {
		c.updateCounters(func(st *metrics.Counters) { st.AddReceivedDups(1) })
	}

	// A second IGate can hear a duplicate. Rejected input, including stale
	// IS2 packets, must never change the filter centre or message routes.
	c.updateOwnPosition(parsed)
	if parsed.From != "" && c.heard != nil {
		c.heard.Add(parsed.From)
	}
}

// updateOwnPosition is called while c.mu is held.
func (c *clientSession) updateOwnPosition(p parser.Parsed) {
	if strings.EqualFold(p.From, c.callSign) && p.HasPosition && p.PacketType.Has(parser.TypePosition) {
		c.position = filter.Position{Lat: p.Lat, Lon: p.Lon}
		c.positionKnown = true
	}
}
