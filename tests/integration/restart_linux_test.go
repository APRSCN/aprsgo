//go:build linux

package integration

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/APRSCN/aprsgo/internal/network/sctpstream"
	"github.com/APRSCN/aprsutils"
)

func TestSCTPInPlaceRestart(t *testing.T) {
	l, err := sctpstream.Listen("127.0.0.1:0")
	if errors.Is(err, syscall.EPROTONOSUPPORT) || errors.Is(err, syscall.EAFNOSUPPORT) || errors.Is(err, syscall.EPERM) {
		t.Skip("kernel does not provide SCTP")
	}
	if err != nil {
		t.Fatal(err)
	}
	address := l.Addr().String()
	_, port, err := net.SplitHostPort(address)
	_ = l.Close()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	cfg := "ServerId TESTING\nPassCode 31421\nMyAdmin Test\nMyEmail test@example.invalid\nRunDir .\nListen A igate sctp 127.0.0.1,::1 " + port + "\n"
	if err = os.WriteFile(filepath.Join(dir, "server.conf"), []byte(cfg), 0600); err != nil {
		t.Fatal(err)
	}
	proc := startTestServer(t, dir, serverBinary, "server.conf")
	dial := func() net.Conn {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		defer cancel()
		conn, err := sctpstream.Dial(ctx, address, "", "")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		if err = conn.SetDeadline(time.Now().Add(20 * time.Second)); err != nil {
			t.Fatal(err)
		}
		return conn
	}
	expect := func(r *bufio.Reader, prefix string) {
		t.Helper()
		got, err := r.ReadString('\n')
		if err != nil || !strings.HasPrefix(got, prefix) {
			t.Fatalf("expected %q, got %q: %v", prefix, got, err)
		}
	}
	conn := dial()
	reader := bufio.NewReader(conn)
	expect(reader, "# APRSGo ")
	if _, err = fmt.Fprintf(conn, "user N5CAL-9 pass %d vers test 1 filter b/SRC\r\n", aprsutils.Passcode("N5CAL-9")); err != nil {
		t.Fatal(err)
	}
	expect(reader, "# logresp N5CAL-9 verified")
	if err = proc.Signal(syscall.SIGUSR2); err != nil {
		t.Fatal(err)
	}
	log := waitForFile(t, filepath.Join(dir, "server.log"), func(b []byte) bool {
		return bytes.Contains(b, []byte("live upgrade failed")) || bytes.Contains(b, []byte("In-place restart complete"))
	})
	if bytes.Contains(log, []byte("live upgrade failed")) {
		t.Fatal("upgrade was refused")
	}
	ack := waitForFile(t, filepath.Join(dir, "liveupgrade.json.old"), json.Valid)
	var result struct {
		Restored int
		PID      int
	}
	if err = json.Unmarshal(ack, &result); err != nil || result.PID != proc.Pid || result.Restored != 1 {
		t.Fatalf("failed to restore association: %s", ack)
	}
	if _, err = conn.Write([]byte("#filter?\r\n")); err != nil {
		t.Fatal(err)
	}
	expect(reader, "# filters: b/SRC")
	expect(bufio.NewReader(dial()), "# APRSGo ")
}
