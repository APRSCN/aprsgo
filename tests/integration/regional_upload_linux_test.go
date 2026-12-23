//go:build linux && interop

package integration

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/APRSCN/aprsutils"
)

// TestRegionalUploads verifies the actual send-only path at a full feed
// receiver behind an independent hub, including legacy IGate input
func TestRegionalUploads(t *testing.T) {
	hub := interopServer{dir: t.TempDir(), id: "POSTHUB", exe: isolatedHub(t)}
	hub.port, hub.monitor = reserveLocalPorts(t)
	hub.start(t)
	remote := hub.station(t, "OBSERVER")
	leaf := interopServer{dir: t.TempDir(), id: "POSTGO", port: 14580, monitor: 14501}
	cfg := fmt.Sprintf(`ServerId %s
PassCode %d
MyAdmin Lab
MyEmail lab@radio.internal
RunDir .
Listen Users igate tcp 0.0.0.0 14580
Listen Submit udpsubmit udp 127.0.0.1 8080
HTTPStatus 127.0.0.1 14501
HTTPUpload 127.0.0.1 8080
Uplink Primary full tcp hub.radio.internal %d
`, leaf.id, aprsutils.Passcode(leaf.id), hub.port)
	if err := os.WriteFile(filepath.Join(leaf.dir, "server.conf"), []byte(cfg), 0600); err != nil {
		t.Fatal(err)
	}
	startTestServer(t, leaf.dir, serverBinary, "server.conf", "-tier2")
	leaf.awaitLink(t, hub.id, "tcp")
	leaf.awaitReadiness(t, http.StatusOK)
	const endpoint = "127.0.0.1:8080"
	const login = "user TEST pass 29939 vers integration 1.0\r\n"
	httpClient := http.Client{Timeout: 5 * time.Second}
	defer httpClient.CloseIdleConnections()
	var body bytes.Buffer
	w := gzip.NewWriter(&body)
	if _, err := io.WriteString(w, login+"TEST>APRS:>via post\rSRC>APRS,WIDE1*,TEST,I:>legacy"); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://"+endpoint+"/", &body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("Content-Encoding", "gzip")
	res, err := httpClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("upload status %d", res.StatusCode)
	}
	if err := remote.conn.SetDeadline(time.Now().Add(6 * time.Second)); err != nil {
		t.Fatal(err)
	}
	checkPacket(t, remote.input, "TEST>APRS,TCPIP*,qAO,POSTGO:>via post")
	checkPacket(t, remote.input, "SRC>APRS,WIDE1*,qAo,TEST:>legacy")
	udp, err := net.DialTimeout("udp4", endpoint, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer udp.Close()
	for _, line := range []string{"TEST>APRS,TCPIP*:>via udp", "SRC>APRS,WIDE1*,qAR,TEST:>modern", "WXS>APRS:>weather"} {
		if _, err := io.WriteString(udp, login+line+"\r\n"); err != nil {
			t.Fatal(err)
		}
	}
	checkPacket(t, remote.input, "TEST>APRS,TCPIP*,qAO,POSTGO:>via udp")
	checkPacket(t, remote.input, "SRC>APRS,WIDE1*,qAo,TEST:>modern")
	checkPacket(t, remote.input, "WXS>APRS,qAO,TEST:>weather")
}
