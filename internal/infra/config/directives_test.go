package config

import (
	"os"
	"strings"
	"testing"
)

const header = `ServerId TESTING
PassCode 31421
MyAdmin "Test Operator"
MyEmail test@example.invalid
RunDir .
`

func TestDirectiveTranslation(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.WriteFile("client.acl", []byte("deny 192.0.2.10\nallow 192.0.2.0/24\n"), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := ReadDirectives(strings.NewReader(header + `ClientTimeout 1d3h2m4s
Listen "Client port" igate tcp :: 14580 acl "client.acl" \
    filter "p/TEST t/m" maxclients 100
Listen "" igate udp :: 14580
HTTPStatus 127.0.0.1 14501
HTTPUpload ::1 8080
Uplink hub1 multiro tcp 127.0.0.1 10152
Uplink hub2 multiro tcp ::1 10152
PeerGroup test udp [::1]:1234 SELF [::1]:1234 REMOTE [::1]:1235
PeerGroupKey 1 example
PeerGroupKeyTransmit 1
`))
	if err != nil {
		t.Fatal(err)
	}
	s := c.Server
	if !c.DirectiveMode || s.ClientTimeout != 97324 || !s.DisallowOtherQProtocols || !s.DisallowUnverified ||
		len(s.Listeners) != 2 || s.Listeners[0].Filter != "p/TEST t/m" || len(s.Listeners[0].ACL) != 2 ||
		s.Listeners[1].Name != "" || s.Listeners[0].MaxClients != 100 || s.HTTPUpload[0].Port != 8080 ||
		s.HTTPStatus[0].Port != 14501 || len(s.Uplinks) != 2 || len(s.PeerGroups[0].Peers) != 1 {
		t.Fatal("configuration was not translated faithfully")
	}
	copy := clone(c)
	copy.Server.PeerKeys[1] = "changed"
	copy.Server.HTTPStatus[0].Port = 1
	if s.PeerKeys[1] != "example" || s.HTTPStatus[0].Port != 14501 {
		t.Fatal("shared mutable snapshot")
	}
}

func TestDirectivesRejectAmbiguousSettings(t *testing.T) {
	for _, suffix := range []string{
		"Listen \"x\" igate tcp :: 14580 acl nonexistent",
		"Listen \"x\" igate tcp :: 14580 maxclients", "ClientTimeout 9999999999d", "UpstreamTimeout 3x",
		"Uplink a multiro tcp ::1 1\nUplink b full tcp ::1 2", "PeerGroupKey 16 private-value", "MagicBadness 42.7",
		"Listen \"unclosed", "HTTPStatus :: 0", "Listen x igate tcp :: 14580 \\",
		"Listen x igate tcp :: 14580 tlscrl revocations.pem", "DisallowLoginCall [abc",
	} {
		_, err := ReadDirectives(strings.NewReader(header + suffix))
		if err == nil || strings.Contains(err.Error(), "private-value") {
			t.Errorf("invalid setting or unsafe error: %v", err)
		}
	}
}

func TestExplicitConfigIgnoresDebugFile(t *testing.T) {
	t.Chdir(t.TempDir())
	for path, body := range map[string]string{"selected.yaml": "server:\n  id: DIRECT\n", "config_debug.yaml": "broken: ["} {
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	c, debug, err := (Source{Path: "selected.yaml"}).Read()
	if err != nil || debug || c.Server.ID != "DIRECT" {
		t.Fatalf("explicit config: %v", err)
	}
}
