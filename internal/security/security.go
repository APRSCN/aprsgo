// Package security implements the configurable safety policies: callsign
// blacklists (login and source), the unverified-transit restriction, and
// helpers shared by the inbound paths.
package security

import (
	"path"
	"strings"

	"github.com/APRSCN/aprsgo/internal/infra/config"
	"github.com/APRSCN/aprsutils"
)

// builtinBogusSourceCalls are source prefixes that are never allowed to
// originate traffic, regardless of configuration.
var builtinBogusSourceCalls = []string{"N0CALL", "NOCALL", "SERVER"}

// Policy is one consistent configuration snapshot for a complete admission pass.
type Policy struct{ rules config.AdmissionPolicy }

// Snapshot takes an independent copy of the active admission rules.
func Snapshot() Policy { return Policy{rules: config.Admission()} }

// ServerID returns the local identifier used for loop detection.
func (p Policy) ServerID() string { return p.rules.ServerID }

// globMatch reports whether name matches the shell-style glob pattern,
// case-insensitively (supporting * and ?).
func globMatch(pattern, name string) bool {
	ok, err := path.Match(strings.ToUpper(pattern), strings.ToUpper(name))
	return err == nil && ok
}

// LoginAllowed reports whether a login callsign is permitted (not matched by
// any disallow_login_call glob).
func LoginAllowed(callsign string) bool {
	return Snapshot().LoginAllowed(callsign)
}

// LoginAllowed applies the reserved names and operator exclusions. A
// regional login can appear in the network path of a gated packet.
func (p Policy) LoginAllowed(callsign string) bool {
	if p.rules.Tier2 && !aprsutils.ValidateLoginCallsign(callsign) {
		return false
	}
	if strings.EqualFold(callsign, "pass") || strings.EqualFold(callsign, p.rules.ServerID) {
		return false
	}
	for _, pat := range p.rules.LoginPatterns {
		if globMatch(pat, callsign) {
			return false
		}
	}
	return true
}

// Regional reports whether the regional APRS-IS profile is active.
func (p Policy) Regional() bool { return p.rules.Tier2 }

// DirectiveMode reports whether the packet framing rules for directive files apply.
func (p Policy) DirectiveMode() bool { return p.rules.DirectiveMode }

// IGateAllowed checks the Q construct and the network path after it.
func (p Policy) IGateAllowed(hops []string) bool {
	if len(p.rules.IGatePatterns) == 0 {
		return true
	}
	inNetwork := false
	for _, hop := range hops {
		if len(hop) == 3 && hop[0] == 'q' {
			inNetwork = true
		}
		if inNetwork {
			for _, pattern := range p.rules.IGatePatterns {
				if globMatch(pattern, hop) {
					return false
				}
			}
		}
	}
	return true
}

// SourceAllowed reports whether a packet source callsign is permitted. The
// built-in bogus list always applies; the configured disallow_source_call
// globs are checked in addition.
func SourceAllowed(srccall string) bool {
	return Snapshot().SourceAllowed(srccall)
}

// ValidPacketCalls applies the published APRS-IS header rules in regional
// mode. Other profiles allow extended source and destination identifiers.
func (p Policy) ValidPacketCalls(source, destination string) bool {
	if !p.rules.Tier2 {
		return true
	}
	station, _, _ := strings.Cut(source, "-")
	return len(station) >= 3 && aprsutils.ValidatePathCallsign(source) && aprsutils.ValidatePathCallsign(destination)
}

// SourceAllowed excludes bogus sources and configured callsign patterns.
func (p Policy) SourceAllowed(srccall string) bool {
	up := strings.ToUpper(strings.TrimSpace(srccall))
	if up == "" {
		return false
	}
	for _, b := range builtinBogusSourceCalls {
		if strings.HasPrefix(up, b) {
			return false
		}
	}
	for _, pat := range p.rules.SourcePatterns {
		if globMatch(pat, up) {
			return false
		}
	}
	return true
}

// DisallowUnverified rejects transit TCPXX/qAX and controls local error replies.
// Local unverified uploads never relay, with either setting.
func DisallowUnverified() bool {
	return Snapshot().DisallowUnverified()
}

// DisallowUnverified reports whether transit packets marked as unverified are
// rejected.
func (p Policy) DisallowUnverified() bool { return p.rules.DisallowUnverified }

// QProtocolID returns the configured accepted q-construct protocol id letter,
// defaulting to "A".
func QProtocolID() string {
	return Snapshot().QProtocolID()
}

// QProtocolID returns the configured protocol identifier or the APRS default A.
func (p Policy) QProtocolID() string {
	id := strings.TrimSpace(p.rules.QProtocolID)
	if id == "" {
		return "A"
	}
	return id
}

// DisallowOtherQProtocols reports whether q-constructs using a different
// protocol id should be dropped.
func DisallowOtherQProtocols() bool {
	return Snapshot().DisallowOtherQProtocols()
}

// DisallowOtherQProtocols reports whether foreign Q protocol identifiers are
// excluded.
func (p Policy) DisallowOtherQProtocols() bool { return p.rules.DisallowOtherProtocols }
