package dataplane

import (
	"testing"

	"github.com/APRSCN/aprsgo/internal/infra/config"
	"github.com/APRSCN/aprsutils/qConstruct"
)

func TestRegionalAEAConversion(t *testing.T) {
	previous := config.Get()
	t.Cleanup(func() { config.Set(previous) })
	admissionConfig()
	c := config.Get()
	raw := "SrC>WIDE1-1*>WIDE2-2>APRS,qAR,HUB:>binary:\xFF>X,Y  "
	if _, err := Validate(raw); err == nil {
		t.Fatal("AEA conversion enabled outside regional mode")
	}
	c.Tier2 = true
	config.Set(c)
	for input, want := range map[string]string{
		raw:                                   "SrC>APRS,WIDE1-1*,WIDE2-2,qAR,HUB:>binary:\xFF>X,Y  ",
		"SRC>DIGI*>DEST:>status":              "SRC>DEST,DIGI*:>status",
		"SRC>DIGI>DEST,GATE,I:>status":        "SRC>DEST,DIGI,GATE,I:>status",
		"SRC>DEST,qAR,GATE:>unchanged > text": "SRC>DEST,qAR,GATE:>unchanged > text",
	} {
		p, err := Validate(input)
		if err != nil || p.Raw != want {
			t.Errorf("Validate(%q) = %q, %v", input, p.Raw, err)
		}
	}
	for _, bad := range []string{
		"SRC>APRS,WIDE>DST:>ambiguous", "SRC>>APRS:>empty", "SRC>DIGI>APRS*:>star",
		"SRC>TCPXX*>APRS:>unverified", "SRC>NOGATE>APRS:>excluded", "SRC>qAR>HUB>APRS:>bad q",
		"SRC>DIGI>APRS,WIDE:>mixed", "SRC>DIGI>DST,qAR,GATE>APRS:>mixed",
	} {
		if p, err := Validate(bad); err == nil {
			t.Errorf("accepted %q as %q", bad, p.Raw)
		}
	}
	input := qConstruct.QConfig{ConnectionType: qConstruct.ConnectionOutboundServer, ClientLogin: "HUB", RemoteIP: "127.0.0.1", IsVerified: true}
	p, err := Prepare(raw, input)
	if err != nil || p.Raw != "SrC>APRS,WIDE1-1*,WIDE2-2,qAR,HUB:>binary:\xFF>X,Y  " {
		t.Errorf("Q processing changed data: %q %v", p.Raw, err)
	}
}
