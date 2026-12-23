package dataplane

import (
	"errors"
	"strings"
	"testing"

	"github.com/APRSCN/aprsgo/internal/infra/config"
	"github.com/APRSCN/aprsutils/qConstruct"
)

func admissionConfig() {
	var c config.StaticConfig
	c.Server.ID = "TESTING"
	c.Server.DisallowUnverified = true
	config.Set(c)
}

func TestRegionalHeaderPolicy(t *testing.T) {
	previous := config.Get()
	t.Cleanup(func() { config.Set(previous) })
	var c config.StaticConfig
	c.DirectiveMode = true
	c.Server.ID = "TESTING"
	for _, raw := range []string{
		"EL>APRS:>short", "SRC-0>APRS:>zero", "SRC>APRS-0:>zero", "SRC-123>APRS:>extended",
		"SRC>APRS-ABC:>extended", "SRC>APRS:}EL>APRS,WIDE1-1,WIDE2-1:>inner",
	} {
		c.Tier2 = false
		config.Set(c)
		if _, err := Validate(raw); err != nil {
			t.Errorf("directive mode dropped %q: %v", raw, err)
		}
		c.Tier2 = true
		config.Set(c)
		if _, err := Validate(raw); !errors.Is(err, ErrInvalidFrame) {
			t.Errorf("regional mode accepted %q: %v", raw, err)
		}
	}
	for _, raw := range []string{"ABC-1>A:>test", "ABC-A2>APRS-15,WIDE1-1*,qAR,N5CAL-1:>status"} {
		if _, err := Validate(raw); err != nil {
			t.Errorf("regional mode rejected %q: %v", raw, err)
		}
	}
}

func TestAdmissionRulesAcrossConnections(t *testing.T) {
	admissionConfig()
	for _, typ := range []qConstruct.ConnectionType{qConstruct.ConnectionVerified, qConstruct.ConnectionDirectUDP, qConstruct.ConnectionOutboundServer} {
		for _, raw := range []string{
			"SRC>APRS,NOGATE:>blocked", "SRC>APRS,RFONLY:>blocked",
			"SRC>APRS,TCPXX*:>blocked", "SRC>APRS,qAX,IGATE:>blocked",
			"SRC>APRS:}INNER>APRS,TCPIP*:>blocked",
			"SRC>APRS:}INNER>APRS,TCPXX*:>blocked",
			"SRC>APRS:?APRS?", "SRC>APRS:}INNER>APRS:?APRS?",
			"SRC>APRS,qAR,TESTING:>loop", "SRC>APRS,qAZ,IGATE:>private",
			"SRC>INVALIDDEST:>invalid", "SRC>APRS:>a\x00b",
			"SRC>APRS:DX de FOO: BAR", "SRC>APRS::KIPSS    :status",
			"SRC>APRS::javaMSG  :status", "SRC>APRS::JAVATITLE:status",
			"SRC>APRS::JAVATITL2:status", "SRC>APRS::USERLIST :status",
		} {
			// UDP submit replaces the received Q suffix with the local qAU.
			if typ == qConstruct.ConnectionDirectUDP && (strings.Contains(raw, "qAR,TESTING") || strings.Contains(raw, "qAZ,")) {
				continue
			}
			_, err := Prepare(raw, qConstruct.QConfig{ClientLogin: "IGATE", ConnectionType: typ, IsVerified: true, RemoteIP: "127.0.0.1"})
			if err == nil {
				t.Errorf("connection %d accepted %q", typ, raw)
			}
		}
	}
}

func TestServerMessagesCannotEnterTransit(t *testing.T) {
	admissionConfig()
	for _, typ := range []qConstruct.ConnectionType{qConstruct.ConnectionVerified, qConstruct.ConnectionDirectUDP, qConstruct.ConnectionOutboundServer} {
		_, err := Prepare("SRC>APRS,qAR,GATE::SERVER   :filter p/ABC{ax", qConstruct.QConfig{
			ClientLogin: "IGATE", ConnectionType: typ, IsVerified: true, RemoteIP: "127.0.0.1",
		})
		if !errors.Is(err, ErrServerMessage) {
			t.Fatalf("connection %d: %v", typ, err)
		}
	}
}

func TestOpaquePayloadAndQExpansion(t *testing.T) {
	admissionConfig()
	cfg := qConstruct.QConfig{ClientLogin: "IGATE", IsVerified: true, ConnectionType: qConstruct.ConnectionVerified}
	raw := "SRC>APRS:$unrecognized payload"
	p, err := Prepare(raw, cfg)
	if err != nil || p.Raw != "SRC>APRS,qAS,IGATE:$unrecognized payload" {
		t.Fatalf("opaque payload: %q, %v", p.Raw, err)
	}
	_, err = Prepare("SRC>APRS:>"+strings.Repeat("x", 500), cfg)
	if !errors.Is(err, ErrInvalidFrame) {
		t.Fatalf("expanded oversized path not rejected: %v", err)
	}
}

func TestUnverifiedPathPolicyIsConfigurable(t *testing.T) {
	admissionConfig()
	c := config.Get()
	c.Server.DisallowUnverified = false
	config.Set(c)
	_, err := Prepare("SRC>APRS,TCPXX*,qAX,IGATE:>existing unverified", qConstruct.QConfig{
		ConnectionType: qConstruct.ConnectionOutboundServer, IsVerified: true, RemoteIP: "127.0.0.1",
	})
	if err != nil {
		t.Fatal(err)
	}
}
