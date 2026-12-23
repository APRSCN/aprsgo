package assets

import (
	"io/fs"
	"net/netip"
	"os"
	"runtime"
	"testing"
	"testing/fstest"

	"github.com/APRSCN/aprsgo/internal/infra/config"
)

func TestFirstRunIsLocal(t *testing.T) {
	data, err := os.ReadFile("../../config.yaml")
	if err != nil {
		t.Fatal(err)
	}
	files := fstest.MapFS{
		"config.yaml":         {Data: data},
		"web/dist/index.html": {Data: []byte("dashboard")},
	}
	t.Chdir(t.TempDir())
	if err := Install(files); err != nil {
		t.Fatal(err)
	}
	if body, err := os.ReadFile("static/index.html"); err != nil || string(body) != "dashboard" {
		t.Fatalf("first run did not install the dashboard: %v", err)
	}
	cfg, _, err := (config.Source{}).Read()
	if err != nil {
		t.Fatal(err)
	}
	s := &cfg.Server
	if len(s.Uplinks) != 0 || len(s.Peer.Peers) != 0 || len(s.PeerGroups) != 0 {
		t.Error("example identity must not contact servers on startup")
	}
	if s.MaxClients <= 0 || !s.DisallowUnverified || !s.DisallowOtherQProtocols {
		t.Error("example must have admission limits")
	}
	check := func(host string) {
		t.Helper()
		addr, err := netip.ParseAddr(host)
		if err != nil || !addr.IsLoopback() {
			t.Errorf("example listens beyond loopback on %q", host)
		}
	}
	for _, l := range s.Listeners {
		check(l.Host)
	}
	check(s.Status.Host)
	const custom = "server:\n  id: LAB\n"
	if err := os.WriteFile("config.yaml", []byte(custom), 0600); err != nil {
		t.Fatal(err)
	}
	if err := Install(files); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile("config.yaml"); err != nil || string(data) != custom {
		t.Fatal("existing configuration was changed")
	}
}

func TestStatusFiles(t *testing.T) {
	files := fstest.MapFS{"web/dist/index.html": {Data: []byte("embedded")}}
	t.Chdir(t.TempDir())
	makeDir := func(name string) {
		t.Helper()
		if err := os.Mkdir(name, 0700); err != nil {
			t.Fatal(err)
		}
	}
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(name, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	makeDir("web")
	write("web/motd.html", "notice")
	write("web/private.txt", "private")
	legacy, err := Dashboard(files, true)
	if err != nil {
		t.Fatal(err)
	}
	if body, err := fs.ReadFile(legacy, "index.html"); err != nil || string(body) != "embedded" {
		t.Fatalf("embedded fallback: %q %v", body, err)
	}
	if body, err := fs.ReadFile(legacy, "motd.html"); err != nil || string(body) != "notice" {
		t.Fatalf("operator notice: %q %v", body, err)
	}
	if _, err := fs.ReadFile(legacy, "private.txt"); err == nil {
		t.Fatal("exposed unrelated file")
	}
	makeDir(webRuntimeDir)
	write("static/index.html", "local")
	native, err := Dashboard(files, false)
	if err != nil {
		t.Fatal(err)
	}
	if body, err := fs.ReadFile(native, "index.html"); err != nil || string(body) != "local" {
		t.Fatalf("custom index: %q %v", body, err)
	}
	if _, err := fs.ReadFile(native, "motd.html"); err == nil {
		t.Fatal("unexpected legacy notice in native mode")
	}
	if runtime.GOOS != "windows" {
		if err := os.Symlink("../web/private.txt", "static/outside"); err != nil {
			t.Fatal(err)
		}
		if _, err := fs.ReadFile(native, "outside"); err == nil {
			t.Fatal("served a symlink outside the status directory")
		}
	}
}
