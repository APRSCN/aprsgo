package config

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestPlainTransportSource(t *testing.T) {
	s := Source{Path: filepath.Join(t.TempDir(), "server.conf"), NoIS2: true}
	write := func(extra string) {
		t.Helper()
		if err := os.WriteFile(s.Path, []byte(header+"Listen Feed fullfeed tcp 127.0.0.1 10152\n"+extra+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("")
	valid, _, err := s.Read()
	if err != nil || !valid.NoIS2 || !valid.Server.Listeners[0].NoIS2Upgrade {
		t.Fatalf("upgrades still enabled or invalid source: %v", err)
	}
	for _, line := range []string{
		"Listen Test is2igate tcp 127.0.0.1 14580",
		"Uplink Test full tcp hub.invalid 10152 is2",
		"PeerGroupKey 1 test-fixture",
		"PeerGroupKeyTransmit 2",
	} {
		write(line)
		if _, _, err = s.Read(); !errors.Is(err, ErrIS2Disabled) {
			t.Errorf("expected plain protocol error: %v", err)
		}
	}
}
