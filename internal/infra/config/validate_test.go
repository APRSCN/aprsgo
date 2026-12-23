package config

import (
	"math"
	"testing"
)

func TestValidateRejectsInvalidServiceSettings(t *testing.T) {
	var base StaticConfig
	base.Server.ID = "TESTING"
	base.Server.Listeners = []ListenerConfig{{Mode: "client", Protocol: "tcp", Host: "::1", Port: 14580}}
	if err := Validate(base); err != nil {
		t.Fatal(err)
	}
	cases := map[string]func(*StaticConfig){
		"identity":             func(c *StaticConfig) { c.Server.ID = "bad id" },
		"negative timeout":     func(c *StaticConfig) { c.Server.LoginTimeout = -1 },
		"overflow buffer":      func(c *StaticConfig) { c.Server.BuffSize = math.MaxInt },
		"overflow port buffer": func(c *StaticConfig) { c.Server.Listeners[0].OBufSize = math.MaxInt },
		"unknown mode":         func(c *StaticConfig) { c.Server.Listeners[0].Mode = "unknown" },
		"unknown transport":    func(c *StaticConfig) { c.Server.Listeners[0].Protocol = "raw" },
		"bad filter":           func(c *StaticConfig) { c.Server.Listeners[0].Filter = "/x" },
		"bad ACL":              func(c *StaticConfig) { c.Server.Listeners[0].ACL = []string{"allow broken-cidr"} },
		"bad port":             func(c *StaticConfig) { c.Server.Listeners[0].Port = 65536 },
		"duplicate port":       func(c *StaticConfig) { c.Server.Listeners = append(c.Server.Listeners, c.Server.Listeners[0]) },
		"TLS missing key":      func(c *StaticConfig) { c.Server.Listeners[0].TLS = true },
		"wrong bind family":    func(c *StaticConfig) { c.Server.UplinkBindV4 = "::1" },
		"Q protocol":           func(c *StaticConfig) { c.Server.QProtocolID = "AA" },
		"passcode":             func(c *StaticConfig) { c.Server.Passcode = "-1" },
		"peer transport": func(c *StaticConfig) {
			c.Server.Peer.Peers = []PeerConfig{{ID: "PEER", Host: "127.0.0.1", Port: 12345, Protocol: "raw"}}
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			c := clone(base)
			mutate(&c)
			if err := Validate(c); err == nil {
				t.Fatal("invalid setting accepted")
			}
		})
	}
}
