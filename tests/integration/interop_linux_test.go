//go:build linux && interop

package integration

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/APRSCN/aprsutils"
)

func isolatedServer(t *testing.T) string {
	t.Helper()
	ref := os.Getenv("APRSGO_TEST_APRSC_BIN")
	if !filepath.IsAbs(ref) {
		t.Fatal("set APRSGO_TEST_APRSC_BIN to an absolute path")
	}
	interfaces, err := net.Interfaces()
	if err != nil {
		t.Fatal(err)
	}
	for _, i := range interfaces {
		if i.Flags&net.FlagUp != 0 && i.Flags&net.FlagLoopback == 0 {
			t.Fatal("run in an isolated loopback-only network namespace")
		}
	}
	return ref
}

func isolatedHub(t *testing.T) string {
	t.Helper()
	ref := isolatedServer(t)
	ips, err := net.DefaultResolver.LookupIPAddr(t.Context(), "hub.radio.internal")
	if err != nil || len(ips) != 1 || !ips[0].IP.IsLoopback() {
		t.Fatal("bind hub.radio.internal to loopback in the isolated namespace")
	}
	return ref
}

// TestServerInterop exercises both ends of each supported link with an
// independent server. Both processes must be isolated from the public network.
func TestServerInterop(t *testing.T) {
	ref := isolatedServer(t)
	for _, transport := range []string{"tcp", "sctp", "tls", "is2-tcp", "is2-sctp", "is2-tls", "signed-udp"} {
		for _, leaf := range []bool{true, false} {
			if transport == "signed-udp" && !leaf {
				continue
			}
			role := "hub"
			if leaf {
				role = "leaf"
			}
			t.Run(role+"/"+transport, func(t *testing.T) { testServerPair(t, ref, transport, leaf) })
		}
	}
}

type interopServer struct {
	dir, id, exe  string
	port, monitor int
	extra         string
}

func (s *interopServer) start(t *testing.T) *os.Process {
	t.Helper()
	cfg := fmt.Sprintf("ServerId %s\nPassCode %d\nMyAdmin Test\nMyEmail test@example.invalid\nRunDir .\nWorkerThreads 2\nListen Feed fullfeed tcp 127.0.0.1 %d\nHTTPStatus 127.0.0.1 %d\n%s", s.id, aprsutils.Passcode(s.id), s.port, s.monitor, s.extra)
	if err := os.WriteFile(filepath.Join(s.dir, "server.conf"), []byte(cfg), 0600); err != nil {
		t.Fatal(err)
	}
	exe := s.exe
	if exe == "" {
		exe = serverBinary
	}
	return startTestServer(t, s.dir, exe, "server.conf")
}

// The status document includes a row per visible client. The 4096-client
// exercise exceeds 1 MiB even with short filters and no metadata
const testStatusLimit = 16 << 20

func (s *interopServer) awaitLink(t *testing.T, other, mode string) string {
	t.Helper()
	type link struct {
		Local    string `json:"addr_loc"`
		Username string `json:"username"`
		Link     string `json:"link"`
		Verified int    `json:"verified"`
	}
	client := http.Client{Timeout: time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	deadline := time.Now().Add(18 * time.Second)
	for {
		var status struct {
			Uplinks []link `json:"uplinks"`
			Peers   []link `json:"peers"`
		}
		res, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/status.json", s.monitor))
		if err == nil {
			err = json.NewDecoder(io.LimitReader(res.Body, testStatusLimit)).Decode(&status)
			_ = res.Body.Close()
		}
		if err == nil {
			links := status.Uplinks
			if mode == "signed-udp" {
				links = status.Peers
			}
			if mode != "signed-udp" && len(links) > 1 {
				t.Fatalf("simultaneous upstream links: %+v", links)
			}
			for _, l := range links {
				wantBinary := mode == "is2" || strings.HasPrefix(mode, "is2-")
				if l.Username == other && (!wantBinary || l.Link == "is2") && (mode != "signed-udp" || l.Verified == 3) {
					return l.Local
				}
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("no %s link from %s to %s, status %+v: %v", mode, s.id, other, status, err)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

type interopStation struct {
	call  string
	conn  net.Conn
	input *bufio.Reader
}

func (s *interopServer) station(t *testing.T, call string) interopStation {
	t.Helper()
	conn := testDial(t, s.port)
	rx := bufio.NewReader(conn)
	if _, err := fmt.Fprintf(conn, "user %s pass %d vers integration 1\r\n", call, aprsutils.Passcode(call)); err != nil {
		t.Fatal(err)
	}
	for {
		line, err := rx.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(line, "# logresp") {
			if !strings.HasPrefix(line, "# logresp "+call+" verified, server "+s.id) {
				t.Fatalf("unexpected logresp %q", line)
			}
			return interopStation{call, conn, rx}
		}
	}
}

func (tx interopStation) sendAndCheck(t *testing.T, rx interopStation) {
	t.Helper()
	if err := rx.conn.SetReadDeadline(time.Now().Add(6 * time.Second)); err != nil {
		t.Fatal(err)
	}
	first := "SRC>DST,qAR," + tx.call + ":>from " + tx.call
	dupe := "SRC>DST,DIGI*,qAR," + tx.call + ":>from " + tx.call
	last := "SRC>DST,qAR," + tx.call + ":>end " + tx.call
	if _, err := io.WriteString(tx.conn, first+"\r\n"+dupe+"\r\n"+last+"\r\n"); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{first, last} {
		for {
			msg, err := rx.input.ReadString('\n')
			if err != nil {
				t.Fatalf("waiting for %q: %v", want, err)
			}
			if strings.HasPrefix(msg, "#") {
				continue
			}
			if strings.TrimRight(msg, "\r\n") != want {
				t.Fatalf("received %q, expected %q", msg, want)
			}
			break
		}
	}
}

func testServerPair(t *testing.T, ref, transport string, aprsgoLeaf bool) {
	t.Helper()
	hub := interopServer{dir: t.TempDir(), id: "TESTHUB"}
	leaf := interopServer{dir: t.TempDir(), id: "TESTLEAF"}
	if aprsgoLeaf {
		hub.exe = ref
	} else {
		leaf.exe = ref
	}
	hub.port, hub.monitor = reserveLocalPorts(t)
	linkPort, second := reserveLocalPorts(t)
	signed := transport == "signed-udp"
	if signed {
		group := func(a, b int, other string) string {
			return fmt.Sprintf("PeerGroup test udp 127.0.0.1:%d %s 127.0.0.1:%d\nPeerGroupKey 1 local-test-only\nPeerGroupKeyTransmit 1\n", a, other, b)
		}
		hub.extra = group(linkPort, second, leaf.id)
		leaf.extra = group(second, linkPort, hub.id)
	} else {
		stream, binary := strings.CutPrefix(transport, "is2-")
		mode, opts := "fullfeed", ""
		if binary {
			mode, opts = "is2fullfeed", " is2"
		}
		certs := ""
		if stream == "tls" {
			pairCredentials(t, hub, leaf)
			stream = "tcp"
			certs = " tlskey key.pem tlscert cert.pem tlsca ca.pem"
			opts += certs
		}
		hub.extra = fmt.Sprintf("Listen Link %s %s 127.0.0.1 %d%s\n", mode, stream, linkPort, certs)
		leaf.extra = fmt.Sprintf("Uplink Hub full %s 127.0.0.1 %d%s\n", stream, linkPort, opts)
	}
	hub.start(t)
	leaf.port, leaf.monitor = reserveLocalPorts(t)
	leaf.start(t)
	leaf.awaitLink(t, hub.id, transport)
	if signed {
		hub.awaitLink(t, leaf.id, transport)
	}
	a, b := leaf.station(t, "N5CAL-1"), hub.station(t, "N5CAL-2")
	a.sendAndCheck(t, b)
	b.sendAndCheck(t, a)
}
