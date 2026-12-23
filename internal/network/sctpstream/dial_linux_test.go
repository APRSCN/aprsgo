//go:build linux

package sctpstream

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/ishidawataru/sctp"
	"golang.org/x/sys/unix"
)

// A loopback handshake can finish between connect and the first RawConn
// callback. A connected socket pair reproduces this state without SCTP
// kernel support. There may be no further writable notification
func TestWaitAlreadyConnected(t *testing.T) {
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC|unix.SOCK_NONBLOCK, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(fds[1])
	file := os.NewFile(uintptr(fds[0]), "established")
	defer file.Close()
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	for range 2 {
		if err := waitConnected(ctx, file); err != nil {
			t.Fatalf("missed completed handshake: %v", err)
		}
	}
	cancel()
	if err := waitConnected(ctx, file); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled connection: %v", err)
	}
}

func TestSCTPUplinkAcknowledgesLoginImmediately(t *testing.T) {
	l, err := listen("127.0.0.1:0")
	if errors.Is(err, unix.EPROTONOSUPPORT) || errors.Is(err, unix.EAFNOSUPPORT) {
		t.Skipf("SCTP unavailable on this kernel: %v", err)
	}
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	conn, err := Dial(ctx, l.Addr().String(), "", "")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	peer, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	timer := func(c *sctpConn) sctp.SackTimer {
		t.Helper()
		var setting *sctp.SackTimer
		if err := c.control(func(s *sctp.SCTPConn) error {
			var e error
			setting, e = s.GetSackTimer()
			return e
		}); err != nil {
			t.Fatal(err)
		}
		return *setting
	}
	active := conn.(*sctpConn)
	normal := timer(peer.(*sctpConn))
	if got := timer(active); got.SackFrequency != 1 {
		t.Errorf("login SACK frequency = %d, want 1", got.SackFrequency)
	}
	for range 2 {
		if err := Unordered(conn); err != nil {
			t.Fatal(err)
		}
		if got := timer(active); got.SackFrequency != normal.SackFrequency || got.SackDelay != normal.SackDelay {
			t.Errorf("data SACK settings %+v, expected %+v", got, normal)
		}
	}
}
