//go:build linux && interop

package integration

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/APRSCN/aprsutils"
)

// TestRegionalFailover takes down two real hubs in turn, recovers the
// original hub and upgrades the regional node without closing its client.
func TestRegionalFailover(t *testing.T) {
	ref := isolatedHub(t)
	primary := interopServer{dir: t.TempDir(), id: "HUBONE", exe: ref}
	backup := interopServer{dir: t.TempDir(), id: "HUBTWO", exe: ref}
	primary.port, primary.monitor = reserveLocalPorts(t)
	first := primary.start(t)
	backup.port, backup.monitor = reserveLocalPorts(t)
	second := backup.start(t)
	leaf := interopServer{dir: t.TempDir(), id: "GOLEAF", port: 14580, monitor: 14501}
	cfg := fmt.Sprintf("ServerId %s\nPassCode %d\nMyAdmin Lab\nMyEmail lab@radio.internal\nRunDir .\nListen Users igate tcp 0.0.0.0 14580\nHTTPStatus 127.0.0.1 14501\nUplink Primary full tcp hub.radio.internal %d\nUplink Spare full tcp hub.radio.internal %d\n", leaf.id, aprsutils.Passcode(leaf.id), primary.port, backup.port)
	path := filepath.Join(leaf.dir, "server.conf")
	if err := os.WriteFile(path, []byte(cfg), 0600); err != nil {
		t.Fatal(err)
	}
	server := startTestServer(t, leaf.dir, serverBinary, "server.conf", "-tier2")
	leaf.awaitLink(t, primary.id, "tcp")
	leaf.awaitReadiness(t, 200)
	station := leaf.station(t, "LOCAL-1")
	if _, err := io.WriteString(station.conn, "#filter b/SRC\r\n"); err != nil {
		t.Fatal(err)
	}
	line, err := station.input.ReadString('\n')
	if err != nil || !strings.Contains(line, "b/SRC") {
		t.Fatalf("filter response %q: %v", line, err)
	}
	primary.station(t, "RADIO-1").sendAndCheck(t, station)
	if err := first.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	backupAddress := leaf.awaitLink(t, backup.id, "tcp")
	leaf.awaitReadiness(t, 200)
	spare := backup.station(t, "RADIO-2")
	spare.sendAndCheck(t, station)
	station.sendAndCheck(t, spare)
	// Fail after both the hub and subscriber queues have drained. A
	// preflight-only failure would not exercise the resume path
	checkFailedHandoff(t, leaf, server, backup.id, backupAddress)
	checkDelivery(t, spare.conn, station.input, "SRC>DST,qAR,RADIO-2:>rollback inbound")
	checkDelivery(t, station.conn, spare.input, "SRC>DST,qAR,LOCAL-1:>rollback outbound")
	if err := server.Signal(syscall.SIGUSR2); err != nil {
		t.Fatal(err)
	}
	ackFile := filepath.Join(leaf.dir, "liveupgrade.json.old")
	waitForFile(t, ackFile, func(data []byte) bool { return bytes.Contains(data, []byte(`"restored":1`)) })
	if err := os.Remove(ackFile); err != nil {
		t.Fatal(err)
	}
	if resumed := leaf.awaitLink(t, backup.id, "tcp"); resumed == "" || resumed != backupAddress {
		t.Fatalf("backup socket changed from %q to %q", backupAddress, resumed)
	}
	checkDelivery(t, spare.conn, station.input, "SRC>DST,qAR,RADIO-2:>same backup")
	if err := second.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	leaf.awaitReadiness(t, 503)
	if _, err := io.WriteString(station.conn, "SRC>DST,qAR,LOCAL-1:>stale\r\n"); err != nil {
		t.Fatal(err)
	}

	primary.dir = t.TempDir()
	primary.start(t)
	leaf.awaitLink(t, primary.id, "tcp")
	leaf.awaitReadiness(t, 200)
	remote := primary.station(t, "RADIO-3")
	remote.sendAndCheck(t, station)
	// Keep the client alive while testing that an invalid regional reload
	// leaves the original route operational.
	if err := os.WriteFile(path, []byte(strings.Replace(cfg, "0.0.0.0 14580", "127.0.0.1 14580", 1)), 0600); err != nil {
		t.Fatal(err)
	}
	if err := server.Signal(syscall.SIGUSR1); err != nil {
		t.Fatal(err)
	}
	waitForFile(t, filepath.Join(leaf.dir, "server.log"), func(data []byte) bool {
		return bytes.Contains(data, []byte("regional server configuration incomplete"))
	})
	if err := os.WriteFile(path, []byte(cfg), 0600); err != nil {
		t.Fatal(err)
	}
	leaf.awaitReadiness(t, 200)
	checkDelivery(t, station.conn, remote.input, "SRC>DST,qAR,LOCAL-1:>fresh")
	if err := server.Signal(syscall.SIGUSR2); err != nil {
		t.Fatal(err)
	}
	waitForFile(t, filepath.Join(leaf.dir, "liveupgrade.json.old"), func(data []byte) bool { return bytes.Contains(data, []byte(`"restored":1`)) })
	leaf.awaitLink(t, primary.id, "tcp")
	leaf.awaitReadiness(t, 200)
	// Repeat RADIO-3's earlier data from another local client, testing
	// the leaf cache independently of the hub's duplicate window.
	secondLocal := leaf.station(t, "LOCAL-2")
	if _, err := io.WriteString(secondLocal.conn, "SRC>DST,qAR,LOCAL-2:>from RADIO-3\r\n"); err != nil {
		t.Fatal(err)
	}
	checkDelivery(t, secondLocal.conn, station.input, "SRC>DST,qAR,LOCAL-2:>after restart")
}

func checkFailedHandoff(t *testing.T, leaf interopServer, proc *os.Process, hubID, address string) {
	t.Helper()
	if err := os.Chmod(leaf.dir, 0500); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := os.Chmod(leaf.dir, 0700); err != nil {
			t.Fatal(err)
		}
	}()
	if err := proc.Signal(syscall.SIGUSR2); err != nil {
		t.Fatal(err)
	}
	log := waitForFile(t, filepath.Join(leaf.dir, "server.log"), func(b []byte) bool {
		return bytes.Contains(b, []byte("live upgrade failed")) || bytes.Contains(b, []byte("In-place restart complete"))
	})
	if !bytes.Contains(log, []byte("Prepared stream sessions")) || !bytes.Contains(log, []byte("create restart state")) {
		t.Fatal("failed handoff did not reach the manifest stage")
	}
	if got := leaf.awaitLink(t, hubID, "tcp"); got != address {
		t.Fatalf("rollback replaced %q with %q", address, got)
	}
	leaf.awaitReadiness(t, http.StatusOK)
}

func checkDelivery(t *testing.T, tx io.Writer, rx *bufio.Reader, packet string) {
	t.Helper()
	if _, err := io.WriteString(tx, packet+"\r\n"); err != nil {
		t.Fatal(err)
	}
	checkPacket(t, rx, packet)
}

func checkPacket(t *testing.T, rx *bufio.Reader, packet string) {
	t.Helper()
	for {
		line, err := rx.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(line, "#") {
			continue
		}
		if strings.TrimRight(line, "\r\n") != packet {
			t.Fatalf("got %q, want %q", line, packet)
		}
		return
	}
}

func (s interopServer) awaitReadiness(t *testing.T, want int) {
	t.Helper()
	client := http.Client{Timeout: time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	until := time.Now().Add(10 * time.Second)
	got := 0
	for {
		r, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/readyz", s.monitor))
		if err == nil {
			got = r.StatusCode
			_ = r.Body.Close()
			if got == want {
				return
			}
		}
		if time.Now().After(until) {
			t.Fatalf("readiness %d, want %d: %v", got, want, err)
		}
		time.Sleep(50 * time.Millisecond)
	}
}
