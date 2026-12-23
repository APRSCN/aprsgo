package config

import (
	"errors"
	"os"
	"reflect"
	"sync"
	"testing"
)

func resetHooks(t *testing.T) {
	t.Helper()
	reloadHooksMu.Lock()
	oldPrepare, oldNotify := prepareHooks, reloadHooks
	prepareHooks, reloadHooks = nil, nil
	reloadHooksMu.Unlock()
	t.Cleanup(func() {
		reloadHooksMu.Lock()
		prepareHooks, reloadHooks = oldPrepare, oldNotify
		reloadHooksMu.Unlock()
	})
}

func TestSnapshotOwnsNestedSlices(t *testing.T) {
	var input StaticConfig
	input.Server.Listeners = []ListenerConfig{{Name: "listener", ACL: []string{"allow 127.0.0.1"}}}
	input.Server.DisallowLoginCall = []string{"BLOCK"}
	input.Server.Peer.Peers = []PeerConfig{{ID: "PEER"}}
	input.Server.PeerGroups = []PeerGroupConfig{{Peers: []PeerConfig{{ID: "GROUP"}}}}
	Set(input)
	input.Server.Listeners[0].ACL[0] = "mutated input"
	got := Get()
	got.Server.DisallowLoginCall[0] = "changed"
	got.Server.Listeners[0].Name = "changed"
	got.Server.Listeners[0].ACL[0] = "changed"
	got.Server.Peer.Peers[0].ID = "changed"
	got.Server.PeerGroups[0].Peers[0].ID = "changed"
	got = Get()
	if got.Server.Listeners[0].Name != "listener" || got.Server.Listeners[0].ACL[0] != "allow 127.0.0.1" || got.Server.DisallowLoginCall[0] != "BLOCK" || got.Server.Peer.Peers[0].ID != "PEER" || got.Server.PeerGroups[0].Peers[0].ID != "GROUP" {
		t.Fatal("configuration shares caller-owned slice storage")
	}
}

func TestPrepareFailureRollsBackInReverseOrder(t *testing.T) {
	resetHooks(t)
	var initial StaticConfig
	initial.Server.ID = "INITIAL"
	Set(initial)
	var events []string
	for _, name := range []string{"first", "second"} {
		RegisterPrepareHook(func(c StaticConfig) (func(), func(), error) {
			events = append(events, "prepare "+name)
			if Get().Server.ID != "INITIAL" {
				t.Fatal("candidate published before prepare")
			}
			return func() { events = append(events, "commit "+name) }, func() { events = append(events, "rollback "+name) }, nil
		})
	}
	failure := errors.New("bind failed")
	RegisterPrepareHook(func(StaticConfig) (func(), func(), error) { return nil, nil, failure })
	candidate := initial
	candidate.Server.ID = "CANDIDATE"
	if err := apply(candidate, true); !errors.Is(err, failure) {
		t.Fatal(err)
	}
	if Get().Server.ID != "INITIAL" {
		t.Fatal("failed candidate published")
	}
	want := []string{"prepare first", "prepare second", "rollback second", "rollback first"}
	if !reflect.DeepEqual(events, want) {
		t.Fatalf("events = %v", events)
	}
}

func TestFreshFileReadAndDebugReset(t *testing.T) {
	resetHooks(t)
	t.Chdir(t.TempDir())
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(name, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("config.yaml", "server:\n  id: NORMAL\n")
	write("config_debug.yaml", "server:\n  id: DEBUG\n  disallow_login_call: [BLOCK]\n")
	previous, oldSource, wasDebug := Get(), source, Debug()
	t.Cleanup(func() {
		Set(previous)
		source = oldSource
		debug.Store(wasDebug)
	})
	if err := Init(Source{}); err != nil {
		t.Fatal(err)
	}
	if !Debug() || Get().Server.ID != "DEBUG" {
		t.Fatal("debug config not applied")
	}
	if err := os.Remove("config_debug.yaml"); err != nil {
		t.Fatal(err)
	}
	if err := Reload(); err != nil {
		t.Fatal(err)
	}
	if Debug() || Get().Server.ID != "NORMAL" || len(Get().Server.DisallowLoginCall) != 0 {
		t.Fatal("deleted settings retained across reload")
	}
	write("config.yaml", "server:\n  id: BROKEN\n  listeners: [\n")
	if err := Reload(); err == nil {
		t.Fatal("invalid YAML accepted")
	}
	if Get().Server.ID != "NORMAL" {
		t.Fatal("parse failure changed live config")
	}
	write("config.yaml", "server:\n  id: BROKEN\n  unknown_option: true\n")
	if err := Reload(); err == nil {
		t.Fatal("unknown option accepted")
	}
}

func TestWatchCleanupIsIdempotent(t *testing.T) {
	Watch()
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(Cleanup)
	}
	wg.Wait()
	Watch()
	Cleanup()
}
