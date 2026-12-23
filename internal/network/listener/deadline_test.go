package listener

import (
	"bufio"
	"io"
	"net"
	"testing"
	"time"

	"github.com/APRSCN/aprsgo/internal/dataplane"
	"github.com/APRSCN/aprsgo/internal/infra/config"
	"github.com/APRSCN/aprsgo/internal/infra/logger"
	"github.com/APRSCN/aprsutils/client"
	"go.uber.org/zap"
)

type readDeadlineConn struct {
	net.Conn
	deadlines chan time.Time
}

func (c *readDeadlineConn) SetReadDeadline(d time.Time) error {
	c.deadlines <- d
	return c.Conn.SetReadDeadline(d)
}

func TestPreloginCommentsDoNotExtendDeadline(t *testing.T) {
	logger.L = zap.NewNop()
	cfg := testConfig()
	cfg.Server.LoginTimeout, cfg.Server.ClientTimeout = 10, 100
	config.Set(cfg)
	dataplane.Default = dataplane.NewBus(10)
	local, remote := net.Pipe()
	defer remote.Close()
	observed := &readDeadlineConn{Conn: local, deadlines: make(chan time.Time, 16)}
	srv := newTCPServer(client.Fullfeed, nil)
	srv.wg.Add(1)
	before := time.Now()
	go srv.handleClient(observed, nil)
	defer srv.Stop()
	nextDeadline := func() time.Time {
		t.Helper()
		select {
		case d := <-observed.deadlines:
			return d
		case <-time.After(3 * time.Second):
			t.Fatal("read deadline not installed")
			return time.Time{}
		}
	}
	first := nextDeadline()
	if first.Before(before.Add(10*time.Second)) || first.After(time.Now().Add(10*time.Second)) {
		t.Fatalf("initial login deadline %v outside connection-start window", first)
	}
	r := bufio.NewReader(remote)
	_ = readLine(t, r, remote)
	for range 3 {
		_ = remote.SetWriteDeadline(time.Now().Add(3 * time.Second))
		if _, err := io.WriteString(remote, "# keepalive\r\n"); err != nil {
			t.Fatal(err)
		}
		if got := readLine(t, r, remote); got != "# pong" {
			t.Fatal(got)
		}
		if got := nextDeadline(); !got.Equal(first) {
			t.Errorf("comment extended login deadline from %v to %v", first, got)
		}
	}
	if _, err := io.WriteString(remote, "user TEST1 pass 17907\r\n"); err != nil {
		t.Fatal(err)
	}
	if got := readLine(t, r, remote); got != "# logresp TEST1 verified, server TESTING" {
		t.Fatal(got)
	}
	if got := nextDeadline(); got.Before(time.Now().Add(90 * time.Second)) {
		t.Fatalf("successful login did not switch to the client idle deadline: %v", got)
	}
}
