package config

import (
	"slices"

	"github.com/APRSCN/aprsgo/internal/is2"
)

// ServerID returns the active identity for protocol replies and keepalives.
func ServerID() string {
	configRWMutex.RLock()
	defer configRWMutex.RUnlock()
	return config.Server.ID
}

// StreamLimits holds the admission limit and the two read timeouts in seconds.
type StreamLimits struct {
	MaxClients, LoginTimeout, ClientTimeout int
}

// SessionLimits reads a consistent snapshot without copying ACLs and key material.
func SessionLimits() StreamLimits {
	configRWMutex.RLock()
	defer configRWMutex.RUnlock()
	s := &config.Server
	return StreamLimits{s.MaxClients, s.LoginTimeout, s.ClientTimeout}
}

// Receipts snapshots only the IS2 settings needed by an incoming packet.
func Receipts() is2.Policy {
	configRWMutex.RLock()
	defer configRWMutex.RUnlock()
	s := &config.Server
	return is2.Policy{Server: s.ID, NoReceived: s.NoReceived, NoAddress: s.NoReceivedAddr, DropByAge: s.ReceivedAgeDrop}
}

// AdmissionPolicy contains only the settings needed to admit a login or packet.
// The caller owns its slices; transport configuration is not copied per packet.
type AdmissionPolicy struct {
	ServerID               string
	QProtocolID            string
	DisallowUnverified     bool
	DisallowOtherProtocols bool
	LoginPatterns          []string
	SourcePatterns         []string
	IGatePatterns          []string
	DirectiveMode          bool
	Tier2                  bool
}

// Admission snapshots identity, call exclusions and packet routing rules.
func Admission() AdmissionPolicy {
	configRWMutex.RLock()
	defer configRWMutex.RUnlock()
	s := &config.Server
	return AdmissionPolicy{
		DirectiveMode: config.DirectiveMode, Tier2: config.Tier2, IGatePatterns: slices.Clone(s.DisallowIGateCall),
		ServerID: s.ID, QProtocolID: s.QProtocolID,
		DisallowUnverified: s.DisallowUnverified, DisallowOtherProtocols: s.DisallowOtherQProtocols,
		LoginPatterns: slices.Clone(s.DisallowLoginCall), SourcePatterns: slices.Clone(s.DisallowSourceCall),
	}
}
