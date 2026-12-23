package dataplane

import (
	"strings"
	"testing"

	"github.com/APRSCN/aprsutils/parser"
)

func TestThirdPartyAdmission(t *testing.T) {
	admissionConfig()
	for _, body := range []string{
		"}blah blah", "}text:opaque",
		"}INNER>DST,NET,GATE:>status",
		"}INNER>DST,NET,GATE:$unrecognized",
		"}INNER>DST,NET,GATE:}SECOND>DST,NET,GATE:>nested",
	} {
		if _, err := Validate("OUTER>APRS:" + body); err != nil {
			t.Errorf("reject %q: %v", body, err)
		}
	}
	for _, body := range []string{
		"}INNER>DST:>no path", "}INNER>DST,GATE:>short path",
		"}INNER>DST,NET,GATE:", "}BAD!>DST,NET,GATE:>bad source",
		"}INNER>BAD!,NET,GATE:>bad dest", "}INNER>DST,NET,BAD!:>bad path",
		"}INNER>DST,NET,GATE:?APRS?", "}INNER>DST,NET,NOGATE:>blocked",
		"}INNER>DST,NET,TCPIP*:>blocked", "}INNER>DST,NET,TCPXX*:>blocked",
		"}INNER>DST,NET,GATE:}BAD!>DST,NET,GATE:>nested invalid",
	} {
		if _, err := Validate("OUTER>APRS:" + body); err == nil {
			t.Errorf("accepted %q", body)
		}
	}
	p := strings.Repeat("OUTER>DST,NET,GATE:}", parser.MaxThirdPartyDepth) + "INNER>DST,NET,GATE:>bounded"
	if _, err := Validate(p); err != nil {
		t.Fatal(err)
	}
	if _, err := Validate("OUTER>DST,NET,GATE:}" + p); err == nil {
		t.Fatal("accepted excessive nesting")
	}
}
