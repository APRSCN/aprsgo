package config

import (
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
)

func writeEnvironmentFixture(t *testing.T, name, body string) {
	t.Helper()
	if err := os.WriteFile(name, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestEnvironmentPrecedence(t *testing.T) {
	t.Chdir(t.TempDir())
	writeEnvironmentFixture(t, "config.yaml", `server:
  id: OLD
  max_clients: 30
  disallow_unverified: true
  disallow_login_call: [BLOCK]
  status: {host: 127.0.0.1, port: 14501}
  peer_keys: {1: old}
log: {level: info, output: file}
`)
	t.Setenv("APRSGO_SERVER_ID", "EXAMPLE")
	t.Setenv("APRSGO_SERVER_MAX_CLIENTS", "0")
	t.Setenv("APRSGO_SERVER_DISALLOW_UNVERIFIED", "false")
	t.Setenv("APRSGO_SERVER_DISALLOW_LOGIN_CALL", "[]")
	t.Setenv("APRSGO_SERVER_STATUS_PORT", "14502")
	t.Setenv("APRSGO_SERVER_LISTENERS_0_PORT", "14581")
	t.Setenv("APRSGO_SERVER_LISTENERS", `[{"mode":"client","protocol":"tcp","port":14580,"max_clients":12,"acl":["allow 127.0.0.1"]}]`)
	t.Setenv("APRSGO_SERVER_PEER_KEYS", `{"2":"new"}`)
	t.Setenv("APRSGO_SERVER_PASSCODE", "01234")
	t.Setenv("APRSGO_SERVER_UPLINKS", `[{"mode":"ro","protocol":"tcp","host":"up.example","port":10152,"tls":true,"server_name":"tls.example"}]`)
	t.Setenv("APRSGO_SERVER_PEERGROUPS", `[{"port":21000,"peers":[{"id":"NODE","host":"127.0.0.1","port":21001}]}]`)
	t.Setenv("APRSGO_SERVER_PEERGROUPS_0_PEERS_0_PORT", "21002")
	t.Setenv("APRSGO_ADMIN_EMAIL", "test@example.invalid")
	t.Setenv("APRSGO_LOG_LEVEL", "warn")
	t.Setenv("APRSGO_LOG_OUTPUT", "stdout")
	t.Setenv("APRSGO_UPGRADE_FDS", "unrelated")
	c, _, err := (Source{LogLevel: "debug"}).Read()
	if err != nil {
		t.Fatal(err)
	}
	s := c.Server
	if s.ID != "EXAMPLE" || s.MaxClients != 0 || s.DisallowUnverified || len(s.DisallowLoginCall) != 0 || s.Status != (Endpoint{"127.0.0.1", 14502}) {
		t.Fatal("scalar or list override lost")
	}
	if len(s.Listeners) != 1 || s.Listeners[0].Port != 14581 || s.Listeners[0].MaxClients != 12 || !slices.Equal(s.Listeners[0].ACL, []string{"allow 127.0.0.1"}) {
		t.Fatal("listener replacement or indexed override lost")
	}
	if len(s.PeerKeys) != 1 || s.PeerKeys[2] != "new" || s.Passcode != "01234" || s.Uplinks[0].ServerName != "tls.example" || s.PeerGroups[0].Peers[0].Port != 21002 {
		t.Fatal("peer, credential or uplink override lost")
	}
	if c.Log.Level != "debug" || c.Log.Output != "stdout" || c.Log.File != "" || c.Admin.Email != "test@example.invalid" {
		t.Fatal("incorrect operator or log settings")
	}
}

func TestEnvironmentRejectsInvalidValues(t *testing.T) {
	t.Chdir(t.TempDir())
	writeEnvironmentFixture(t, "test.json", `{"server":{"id":"TESTING"}}`)
	src := Source{Path: "test.json"}
	for _, test := range []struct{ key, value string }{
		{"APRSGO_SERVER_MAX_CLIENTS", "1e2"},
		{"APRSGO_LOG_COMPRESS", "not-a-boolean"},
		{"APRSGO_SERVER_UNKNOWN", "hidden"},
		{"APRSGO_SERVER_LISTENERS_0_HOST", "absent"},
		{"APRSGO_SERVER_LISTENERS", `[{"max_client":1}]`},
		{"APRSGO_SERVER_HTTP_STATUS", `[{"port":null}]`},
		{"APRSGO_SERVER_UPLINKS", "[] []"},
		{"APRSGO_SERVER_PEER_KEYS", `{"bad":"secret"}`},
		{"APRSGO_SERVER_PASSCODE_FILE", "absent-secret"},
	} {
		t.Run(test.key, func(t *testing.T) {
			t.Setenv(test.key, test.value)
			_, _, err := src.Read()
			if !errors.Is(err, ErrEnvironment) || !strings.Contains(err.Error(), test.key) || strings.Contains(err.Error(), test.value) {
				t.Fatalf("expected a redacted variable error, got %v", err)
			}
		})
	}
	t.Setenv("APRSGO_SERVER_STATUS_PORT", "65536")
	if _, _, err := src.Read(); err == nil {
		t.Fatal("environment bypassed endpoint validation")
	}
}

func TestEnvironmentSecretReload(t *testing.T) {
	resetHooks(t)
	t.Chdir(t.TempDir())
	previous, oldSource, wasDebug := Get(), source, Debug()
	t.Cleanup(func() {
		Set(previous)
		source = oldSource
		debug.Store(wasDebug)
	})
	body := strings.Replace(header, "PassCode 31421\n", "", 1)
	writeEnvironmentFixture(t, "node.conf", body)
	writeEnvironmentFixture(t, "pass", "1234\r\n")
	writeEnvironmentFixture(t, "keys", "{\"1\":\"key\"}\n")
	t.Setenv("APRSGO_SERVER_PASSCODE_FILE", "pass")
	t.Setenv("APRSGO_SERVER_PEER_KEYS_FILE", "keys")
	if _, err := ReadDirectives(strings.NewReader(body)); err == nil {
		t.Fatal("standalone directive parser consumed process settings")
	}
	if err := Init(Source{Path: "node.conf"}); err != nil {
		t.Fatal(err)
	}
	if Get().Server.Passcode != "1234" || Get().Server.PeerKeys[1] != "key" {
		t.Fatal("missing secret file settings")
	}
	writeEnvironmentFixture(t, "pass", "6789")
	if err := Reload(); err != nil || Get().Server.Passcode != "6789" {
		t.Fatalf("secret rotation failed: %v", err)
	}
	for _, invalid := range []string{"", "invalid-pass", strings.Repeat("0", maxSecretBytes+1)} {
		writeEnvironmentFixture(t, "pass", invalid)
		if err := Reload(); err == nil || strings.Contains(err.Error(), "invalid-pass") || Get().Server.Passcode != "6789" {
			t.Fatalf("invalid secret reload: %v", err)
		}
	}
	t.Setenv("APRSGO_SERVER_PASSCODE", "4567")
	if err := Reload(); !errors.Is(err, ErrEnvironment) || strings.Contains(err.Error(), "4567") {
		t.Fatalf("ambiguous secret accepted or disclosed: %v", err)
	}
}
