//go:build linux && interop

package integration

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/APRSCN/aprsutils"
)

// TestRegionalStreamsDuringUpgrade keeps both sources writing across exec.
// Require the same regional socket and every packet in each direction.
func TestRegionalStreamsDuringUpgrade(t *testing.T) {
	for _, transport := range []string{"tcp", "sctp", "is2-tcp", "is2-sctp"} {
		t.Run(transport, func(t *testing.T) { continuousUpgrade(t, transport, false) })
	}
	t.Run("native-tcp-without-pid-file", func(t *testing.T) { continuousUpgrade(t, "tcp", true) })
}

func continuousUpgrade(t *testing.T, transport string, native bool) {
	t.Helper()
	hub := interopServer{dir: t.TempDir(), id: "FLOWHUB", exe: isolatedHub(t)}
	hub.port, hub.monitor = reserveLocalPorts(t)
	link, _ := reserveLocalPorts(t)
	stream, binary := strings.CutPrefix(transport, "is2-")
	prefix, suffix := "", ""
	if binary {
		prefix, suffix = "is2", " is2"
	}
	hub.extra = fmt.Sprintf("Listen Full %sfullfeed %s 127.0.0.1 %d\n", prefix, stream, link)
	hub.start(t)
	remote := hub.station(t, "RADIO-1")
	leaf := interopServer{dir: t.TempDir(), id: "FLOWGO", port: 14580, monitor: 14501}
	cfg := fmt.Sprintf("ServerId %s\nPassCode %d\nMyAdmin Lab\nMyEmail lab@radio.internal\nRunDir .\nListen Users igate tcp 0.0.0.0 14580\nHTTPStatus 127.0.0.1 14501\nUplink Primary full %s hub.radio.internal %d%s\n", leaf.id, aprsutils.Passcode(leaf.id), stream, link, suffix)
	file := "server.conf"
	flags := []string{"-tier2"}
	if native {
		file = "server.yaml"
		flags = append(flags, "-p", "")
		cfg = fmt.Sprintf(`admin: {name: Lab, email: lab@radio.internal}
server:
  id: %s
  passcode: "%d"
  run_dir: .
  disallow_unverified: true
  disallow_other_q_protocols: true
  listeners: [{mode: igate, protocol: tcp, host: 0.0.0.0, port: 14580}]
  http_status: [{host: 127.0.0.1, port: 14501}]
  uplinks: [{name: Primary, mode: full, protocol: tcp, host: hub.radio.internal, port: %d}]
`, leaf.id, aprsutils.Passcode(leaf.id), link)
	}
	if err := os.WriteFile(filepath.Join(leaf.dir, file), []byte(cfg), 0600); err != nil {
		t.Fatal(err)
	}
	proc := startTestServer(t, leaf.dir, serverBinary, file, flags...)
	original := leaf.awaitLink(t, hub.id, transport)
	local := leaf.station(t, "LOCAL-1")
	watch := leaf.station(t, "LOCAL-2")
	if _, err := io.WriteString(watch.conn, "#filter b/INSIDE/OUTSIDE\r\n"); err != nil {
		t.Fatal(err)
	}
	if line, err := watch.input.ReadString('\n'); err != nil || !strings.Contains(line, "b/INSIDE/OUTSIDE") {
		t.Fatalf("filter response %q: %v", line, err)
	}

	// Receivers can buffer the small, bounded streams without the driver
	// synchronising writes with responses, even across a restart
	send := func(n int) {
		t.Helper()
		if _, err := io.WriteString(local.conn, flowLine(true, n)); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(remote.conn, flowLine(false, n)); err != nil {
			t.Fatal(err)
		}
	}
	ticker := time.NewTicker(4 * time.Millisecond)
	defer ticker.Stop()
	const total = 500
	for i := range total {
		<-ticker.C
		if i == total/4 {
			if err := proc.Signal(syscall.SIGUSR2); err != nil {
				t.Fatal(err)
			}
		}
		send(i)
	}
	waitForFile(t, filepath.Join(leaf.dir, "liveupgrade.json.old"), func(b []byte) bool {
		return bytes.Contains(b, []byte(`"restored":2`))
	})
	if resumed := leaf.awaitLink(t, hub.id, transport); resumed == "" || resumed != original {
		t.Fatalf("uplink was replaced: %q became %q", original, resumed)
	}
	leaf.awaitReadiness(t, 200)
	// The markers fence earlier traffic, including the last timed packet
	send(total)
	inside, inbound := readFlows(t, watch, total, false)
	outbound, _ := readFlows(t, remote, total, true)
	t.Logf("continuous upgrade: sent_each=%d local=%d from_hub=%d to_hub=%d", total, inside, inbound, outbound)
	if inside != total {
		t.Errorf("local flow lost %d packets", total-inside)
	}
	if inbound != total || outbound != total {
		t.Fatalf("missing %d inbound and %d outbound packets", total-inbound, total-outbound)
	}
}

func flowLine(local bool, n int) string {
	route := "OUTSIDE>APRS,qAR,RADIO-1"
	if local {
		route = "INSIDE>APRS,qAR,LOCAL-1"
	}
	return route + ":>flow-" + strconv.Itoa(n) + "\r\n"
}

func readFlows(t *testing.T, station interopStation, end int, hub bool) (int, int) {
	t.Helper()
	if err := station.conn.SetReadDeadline(time.Now().Add(8 * time.Second)); err != nil {
		t.Fatal(err)
	}
	last := [2]int{-1, -1}
	var counts [2]int
	for last[0] != end || !hub && last[1] != end {
		line, err := station.input.ReadString('\n')
		if err != nil {
			t.Fatalf("at %s after %v: %v", station.call, last, err)
		}
		if strings.HasPrefix(line, "#") {
			continue
		}
		which := 0
		if strings.HasPrefix(line, "OUTSIDE>") {
			which = 1
		}
		_, seq, ok := strings.Cut(line, ":>flow-")
		n, err := strconv.Atoi(strings.TrimSuffix(seq, "\r\n"))
		if !ok || err != nil || n <= last[which] || n > end || hub && which != 0 || line != flowLine(which == 0, n) {
			t.Fatalf("at %s after %v: unexpected packet %q", station.call, last, line)
		}
		if n != last[which]+1 {
			t.Errorf("at %s on flow %d, expected sequence %d and received %d", station.call, which, last[which]+1, n)
		}
		last[which] = n
		if n != end {
			counts[which]++
		}
	}
	return counts[0], counts[1]
}
