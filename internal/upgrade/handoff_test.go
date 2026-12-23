//go:build unix

package upgrade

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestInitialInvocation(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "current")
	if err := os.Symlink(exe, path); err != nil {
		t.Fatal(err)
	}
	if arg, want := initialInvocation([]string{path}); arg != path || want != path {
		t.Fatalf("release alias lost: %q, %q", arg, want)
	}
	for _, name := range []string{"aprsgo", filepath.Dir(path), path + ".missing"} {
		if _, got := initialInvocation([]string{name}); got != "" {
			t.Errorf("accepted unrelated invocation %q", name)
		}
	}
}

// TestUpgradeChildProcess runs only in a subprocess started by the tests below.
func TestUpgradeChildProcess(t *testing.T) {
	mode := os.Getenv("APRSGO_TEST_UPGRADE_MODE")
	if mode == "" {
		return
	}
	if err := PrepareChild(); err != nil {
		t.Fatal(err)
	}
	defer CleanupChild()
	if mode == "reject" {
		os.Exit(23)
	}
	if mode == "bad-ready" {
		_, _ = childState.ready.Write([]byte{'X'})
		time.Sleep(time.Minute)
		return
	}
	if mode == "bad-activate" {
		_, _ = childState.ready.Write([]byte{'R'})
		if err := readMarker(childState.activate, 'G'); err != nil {
			t.Fatal(err)
		}
		_, _ = childState.ready.Write([]byte{'X'})
		time.Sleep(time.Minute)
		return
	}
	ln, err := ListenTCP(os.Getenv("APRSGO_TEST_UPGRADE_ADDR"))
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			_, _ = fmt.Fprint(conn, "CHILD\n")
			_ = conn.Close()
		}
	}()
	if mode == "silent" {
		if err := os.WriteFile(os.Getenv("APRSGO_TEST_UPGRADE_STARTED"), []byte("started"), 0600); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Minute)
		return
	}
	if err := NotifyReady(context.Background()); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Minute)
}

func childCommand(t *testing.T, mode, addr string) (string, []string) {
	t.Helper()
	t.Setenv("APRSGO_TEST_UPGRADE_MODE", mode)
	t.Setenv("APRSGO_TEST_UPGRADE_ADDR", addr)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return exe, []string{exe, "-test.run=^TestUpgradeChildProcess$"}
}

func assertSocketReply(t *testing.T, addr, want string) {
	t.Helper()
	conn, err := net.DialTimeout("tcp", addr, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(time.Second))
	buf := make([]byte, 32)
	n, err := conn.Read(buf)
	if err != nil {
		t.Fatal(err)
	}
	if string(buf[:n]) != want {
		t.Fatalf("reply %q, want %q", buf[:n], want)
	}
}

func TestReadyReplacementAdoptsSocketAndClosesUnusedInheritance(t *testing.T) {
	resetState(t)
	const key = "127.0.0.1:0"
	parent, err := ListenTCP(key)
	if err != nil {
		t.Fatal(err)
	}
	defer parent.Close()
	unused, err := ListenTCP("[::1]:0")
	if err != nil {
		t.Fatal(err)
	}
	defer unused.Close()
	unusedAddr := unused.Addr().String()
	exe, args := childCommand(t, "ready", key)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	child, err := startReplacement(ctx, exe, args)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = child.Kill(); _, _ = child.Wait() }()
	addr := parent.Addr().String()
	_ = parent.Close()
	assertSocketReply(t, addr, "CHILD\n")
	_ = unused.Close()
	rebound, err := net.Listen("tcp", unusedAddr)
	if err != nil {
		t.Fatalf("child retained unused inherited socket: %v", err)
	}
	_ = rebound.Close()
}

func TestRejectedChildLeavesParentListenerUsable(t *testing.T) {
	for _, mode := range []string{"reject", "bad-ready", "bad-activate"} {
		t.Run(mode, func(t *testing.T) {
			resetState(t)
			parent, err := ListenTCP("127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer parent.Close()
			exe, args := childCommand(t, mode, "127.0.0.1:0")
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if child, err := startReplacement(ctx, exe, args); err == nil || child != nil {
				t.Fatal("failed child was activated")
			}
			done := make(chan struct{})
			go func() {
				defer close(done)
				conn, err := parent.Accept()
				if err == nil {
					_, _ = fmt.Fprint(conn, "PARENT\n")
					_ = conn.Close()
				}
			}()
			assertSocketReply(t, parent.Addr().String(), "PARENT\n")
			<-done
		})
	}
}

func TestCancelledUnreadyChildCannotAcceptParentTraffic(t *testing.T) {
	resetState(t)
	parent, err := ListenTCP("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer parent.Close()
	started := filepath.Join(t.TempDir(), "child-started")
	t.Setenv("APRSGO_TEST_UPGRADE_STARTED", started)
	exe, args := childCommand(t, "silent", "127.0.0.1:0")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan error, 1)
	go func() { _, err := startReplacement(ctx, exe, args); result <- err }()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(started); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("child did not start")
		}
		time.Sleep(time.Millisecond)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 10 {
			conn, err := parent.Accept()
			if err != nil {
				return
			}
			_, _ = fmt.Fprint(conn, "PARENT\n")
			_ = conn.Close()
		}
	}()
	for range 10 {
		assertSocketReply(t, parent.Addr().String(), "PARENT\n")
	}
	<-done
	cancel()
	select {
	case err := <-result:
		if err == nil {
			t.Fatal("unready child reported success")
		}
	case <-time.After(time.Second):
		t.Fatal("cancel did not kill and reap the child")
	}
}

func TestCloneRollbackRetainsHandoffRegistration(t *testing.T) {
	resetState(t)
	const key = "127.0.0.1:0"
	original, err := ListenTCP(key)
	if err != nil {
		t.Fatal(err)
	}
	defer original.Close()
	clone, err := CloneTCP(key, original)
	if err != nil {
		t.Fatal(err)
	}
	_ = clone.Close()
	keys, files, err := duplicateSockets()
	if err != nil {
		t.Fatal(err)
	}
	defer closeFiles(files)
	if len(keys) != 1 || keys[0] != tcpKey(key) {
		t.Fatal("rollback removed original registration")
	}
}

func TestUnreadyChildTimesOut(t *testing.T) {
	resetState(t)
	l, err := ListenTCP("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	t.Setenv("APRSGO_TEST_UPGRADE_STARTED", filepath.Join(t.TempDir(), "started"))
	exe, args := childCommand(t, "silent", "127.0.0.1:0")
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if child, err := startReplacement(ctx, exe, args); err == nil || child != nil {
		t.Fatal("unready child accepted")
	}
	if ctx.Err() == nil {
		t.Fatal("child ended before timeout")
	}
}
