package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/APRSCN/aprsutils"
)

func regionalConfig() StaticConfig {
	var c StaticConfig
	s := &c.Server
	s.ID = "LOCAL-1"
	s.Passcode = strconv.Itoa(aprsutils.Passcode(s.ID))
	c.Admin.Name = "Radio Operator"
	c.Admin.Email = "station@radio.private"
	s.DisallowUnverified, s.DisallowOtherQProtocols = true, true
	s.Listeners = []ListenerConfig{{Host: "::", Port: 14580, Mode: "igate", Protocol: "tcp"}}
	s.HTTPStatus = []Endpoint{{Host: "0.0.0.0", Port: 14501}}
	s.Uplinks = []UplinkConfig{{Host: "hub.radio.private", Protocol: "tcp", Port: 10152, Mode: "full"}, {Host: "backup.radio.private", Port: 10152, Protocol: "tcp", Mode: "fullfeed", Group: "default"}}
	s.FileLimit = 4096
	s.HTTPMaxClients = 100
	s.MaxClients = 1000
	return c
}

func TestRegionalProfile(t *testing.T) {
	c := regionalConfig()
	if err := Validate(c); err != nil {
		t.Fatal(err)
	}
	if err := ValidateTier2(c); err != nil {
		t.Fatal(err)
	}
	if w := Tier2Warnings(c); len(w) != 0 {
		t.Fatal(w)
	}
	for name, mutate := range map[string]func(*StaticConfig){
		"exclude every login":      func(c *StaticConfig) { c.Server.DisallowLoginCall = []string{"ABC", "*"} },
		"exclude every origin":     func(c *StaticConfig) { c.Server.DisallowSourceCall = []string{"???*"} },
		"exclude all Q constructs": func(c *StaticConfig) { c.Server.DisallowIGateCall = []string{"qa?"} },
		"passcode":                 func(c *StaticConfig) { c.Server.Passcode = "2345" },
		"reserved IPv4 ID": func(c *StaticConfig) {
			c.Server.ID = "C0A80001"
			c.Server.Passcode = strconv.Itoa(aprsutils.Passcode(c.Server.ID))
		},
		"identity": func(c *StaticConfig) {
			c.Server.ID = "N0CALL"
			c.Server.Passcode = strconv.Itoa(aprsutils.Passcode(c.Server.ID))
		},
		"email":           func(c *StaticConfig) { c.Admin.Email = "call@example.com" },
		"missing status":  func(c *StaticConfig) { c.Server.HTTPStatus = nil },
		"unverified":      func(c *StaticConfig) { c.Server.DisallowUnverified = false },
		"other protocols": func(c *StaticConfig) { c.Server.DisallowOtherQProtocols = false },
		"other ID":        func(c *StaticConfig) { c.Server.QProtocolID = "B" },
		"masquerade":      func(c *StaticConfig) { c.Server.LoginBanner = "other" },
		"RO":              func(c *StaticConfig) { c.Server.Uplinks[0].Mode = "ro" },
		"missing":         func(c *StaticConfig) { c.Server.Uplinks = nil },
		"parallel":        func(c *StaticConfig) { c.Server.Uplinks[0].Group = "second" },
		"mesh":            func(c *StaticConfig) { c.Server.Peer.Peers = []PeerConfig{{ID: "TEST"}} },
		"loopback":        func(c *StaticConfig) { c.Server.Listeners[0].Host = "[::ffff:127.0.0.1]" },
		"fixed filter":    func(c *StaticConfig) { c.Server.Listeners[0].Filter = "t/m" },
		"fullfeed":        func(c *StaticConfig) { c.Server.Listeners[0].Mode = "fullfeed" },
		"deny all":        func(c *StaticConfig) { c.Server.Listeners[0].ACL = []string{"deny 0.0.0.0/0"} },
		"direct binary":   func(c *StaticConfig) { c.Server.Listeners[0].IS2 = true },
		"TLS only":        func(c *StaticConfig) { c.Server.Listeners[0].TLS = true },
	} {
		t.Run(name, func(t *testing.T) {
			c := regionalConfig()
			mutate(&c)
			err := ValidateTier2(c)
			if !errors.Is(err, ErrTier2Profile) || !errors.Is(fmt.Errorf("config: %w", err), ErrTier2Profile) {
				t.Fatalf("missing profile error: %v", err)
			}
			if strings.Contains(err.Error(), c.Server.Passcode) {
				t.Fatal("diagnostics exposed passcode")
			}
		})
	}
	c.Server.DisallowLoginCall = []string{"N0CALL*", "??*"}
	c.Server.DisallowSourceCall = []string{"PIRATE*", "????*"}
	c.Server.DisallowIGateCall = []string{"qAY", "GATE-*"}
	if err := ValidateTier2(c); err != nil {
		t.Fatalf("targeted exclusions were refused: %v", err)
	}
	for _, host := range []string{"*", "100.300.1.2", "hub..private", "hub.host-", "hub_1.domain", "hub!.private", ".hub", "LOCALHOST.", "10.localhost", "127.0.0.2", "::1", "::", "[::ffff:127.0.0.1]", "192.0.2.3", "2001:db8::2", "hub.invalid", "Asia.Aprs2.Net.", "rotate.aprs.net"} {
		c.Server.Uplinks[0].Host = host
		if !errors.Is(ValidateTier2(c), ErrTier2Profile) {
			t.Errorf("accepted upstream %q", host)
		}
	}
}

func TestRegionalFilterReachability(t *testing.T) {
	for _, test := range []struct {
		host  string
		rules []string
		want  bool
	}{
		{"::", nil, true},
		{"::1", nil, false},
		{"0.0.0.0", []string{"allow 127.0.0.1"}, false},
		{"::", []string{"allow ::1", "allow 224.0.0.0/4"}, false},
		{"0.0.0.0", []string{"allow ::/0"}, false},
		{"fd00::2", []string{"allow 0.0.0.0/0"}, false},
		{"::", []string{"deny ::/0", "allow 192.168.1.0/24"}, true},
		{"::", []string{"deny 0.0.0.0/1", "deny 128.0.0.0/1", "allow 0.0.0.0/0"}, false},
		{"::", []string{"deny 192.168.1.0/24", "allow ::ffff:192.168.1.1"}, false},
		{"::", []string{"deny ::ffff:192.168.1.0/121", "allow 192.168.1.0/24"}, true},
		{"::", []string{"allow 10.2.3.4", "deny 0.0.0.0/0"}, true},
		{"192.168.1.1", []string{"deny 10.0.0.0/8", "allow 10.2.3.4"}, false},
		{"::", []string{"deny fd00::/9", "deny fd80::/9", "allow fd00::/8"}, false},
		{"::", []string{"allow fe80::/10", "allow 0.0.0.0", "allow 169.254.3.2"}, false},
	} {
		c := regionalConfig()
		c.Server.Listeners[0].Host = test.host
		c.Server.Listeners[0].ACL = test.rules
		if got := ValidateTier2(c) == nil; got != test.want {
			t.Errorf("bind %q rules %v: got %t want %t", test.host, test.rules, got, test.want)
		}
	}
}

func TestRegionalHubAndCapacity(t *testing.T) {
	c := regionalConfig()
	c.Server.Uplinks[1].Host = "HUB.Radio.Private."
	if !errors.Is(ValidateTier2(c), ErrTier2Profile) {
		t.Error("duplicate failover endpoint accepted")
	}
	c = regionalConfig()
	c.Server.HTTPMaxClients = 0
	if len(Tier2Warnings(c)) == 0 {
		t.Error("missing headroom warning for default HTTP limit")
	}
	c.Server.HTTPMaxClients = 50
	c.Server.FileLimit = c.Server.MaxClients + 200
	if len(Tier2Warnings(c)) == 0 {
		t.Error("missing upgrade headroom warning")
	}
}

func TestRegionalSourceChecksEveryRead(t *testing.T) {
	path := filepath.Join(t.TempDir(), "node.conf")
	src := Source{Path: path, Tier2: true}
	plain := Source{Path: path}
	template, err := os.ReadFile("../../../deploy/tier2.example.conf")
	if err != nil {
		t.Fatal(err)
	}
	c := regionalConfig()
	valid := strings.NewReplacer("NOCALL", c.Server.ID, "PassCode 0", "PassCode "+c.Server.Passcode, "Change me", c.Admin.Name,
		"operator@example.invalid", c.Admin.Email, "127.0.0.1 14580", "0.0.0.0 14580", "assigned-hub.invalid", "hub.radio.private").Replace(string(template))
	if err = os.WriteFile(path, []byte(valid), 0600); err != nil {
		t.Fatal(err)
	}
	parsed, _, err := src.Read()
	if err != nil {
		t.Fatal(err)
	}
	if !parsed.Tier2 {
		t.Fatal("regional policy lost after validation")
	}
	if len(Tier2Warnings(parsed)) != 2 {
		t.Fatal("expected proxy and failover checks")
	}
	if err = os.WriteFile(path, template, 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err = src.Read(); !errors.Is(err, ErrTier2Profile) {
		t.Fatalf("replacement bypassed policy: %v", err)
	}
	if _, _, err = plain.Read(); err != nil {
		t.Fatalf("optional policy affected ordinary validation: %v", err)
	}
}

func TestNativeRegionalIdentityChangeRequiresRestart(t *testing.T) {
	resetHooks(t)
	previous, oldSource, wasDebug := Get(), source, Debug()
	t.Cleanup(func() {
		Set(previous)
		source = oldSource
		debug.Store(wasDebug)
	})
	src := Source{Path: filepath.Join(t.TempDir(), "node.yaml"), Tier2: true}
	write := func(id string, ttl int) {
		t.Helper()
		body := fmt.Sprintf(`admin: {name: Operator, email: contact@radio.internal}
server:
  id: %s
  passcode: "%d"
  last_position_cache: %d
  disallow_unverified: true
  disallow_other_q_protocols: true
  listeners: [{mode: igate, protocol: tcp, host: 0.0.0.0, port: 14580}]
  http_status: [{host: 127.0.0.1, port: 14501}]
  uplinks: [{mode: full, protocol: tcp, host: hub.radio.internal, port: 10152}]
`, id, aprsutils.Passcode(id), ttl)
		if err := os.WriteFile(src.Path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("NODE1", 0)
	if err := Init(src); err != nil {
		t.Fatal(err)
	}
	if c := Get(); c.DirectiveMode || !c.Tier2 || c.Server.LastPositionCache != 86400 {
		t.Fatal("incorrect native regional defaults")
	}
	write("NODE2", 120)
	if err := Reload(); !errors.Is(err, ErrRestartRequired) {
		t.Fatalf("identity change: %v", err)
	}
	if c := Get(); c.Server.ID != "NODE1" || c.Server.LastPositionCache != 86400 {
		t.Fatal("partial reload changed the active regional configuration")
	}
	write("NODE1", 120)
	if err := Reload(); err != nil || Get().Server.LastPositionCache != 120 {
		t.Fatalf("valid reload failed: %v", err)
	}
}
