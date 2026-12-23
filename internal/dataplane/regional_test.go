package dataplane

import (
	"errors"
	"testing"

	"github.com/APRSCN/aprsgo/internal/infra/config"
	"github.com/APRSCN/aprsutils/qConstruct"
)

func TestRegionalPathAdmission(t *testing.T) {
	previous := config.Get()
	t.Cleanup(func() { config.Set(previous) })
	admissionConfig()
	c := config.Get()
	c.Tier2 = true
	c.Server.DisallowOtherQProtocols = true
	config.Set(c)

	verified := qConstruct.QConfig{ClientLogin: "LOCAL", ConnectionType: qConstruct.ConnectionVerified, IsVerified: true}
	for _, packet := range []string{
		"SRC>DST,qA?,GATE:>bad type",
		"SRC>DST,qAR,ONE,qAS,TWO:>multiple Q constructs",
		"LOCAL>DST,qBR,HUB:>wrong network",
		"LOCAL>DST,qAZ,LOCAL:>local only",
	} {
		if _, err := Prepare(packet, verified); !errors.Is(err, ErrQDrop) {
			t.Errorf("expected Q rejection of %q, got %v", packet, err)
		}
	}
	for _, packet := range []string{
		"SRC>DST,qAS,C0A80001:>trace address",
		"SRC>qAR,VIA,qAS,LOCAL:>Q in destination",
		"SRC>DST,qAY,HUB:>unknown type",
	} {
		if _, err := Prepare(packet, verified); err != nil {
			t.Errorf("unexpected rejection of %q: %v", packet, err)
		}
	}
	udp := qConstruct.QConfig{ClientLogin: "LOCAL", ConnectionType: qConstruct.ConnectionDirectUDP, IsVerified: true}
	if _, err := Prepare("SRC>DST,qAS,HUB,OTHER:>ambiguous", udp); !errors.Is(err, ErrQDrop) {
		t.Errorf("multiple UDP trace IDs: %v", err)
	}
	if _, err := Prepare("SRC>DST,qAS,HUB:>one", udp); err != nil {
		t.Errorf("single UDP trace ID: %v", err)
	}
}
