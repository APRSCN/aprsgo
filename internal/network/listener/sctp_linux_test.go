//go:build linux

package listener

import (
	"bufio"
	"errors"
	"io"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/APRSCN/aprsgo/internal/dataplane"
	"github.com/APRSCN/aprsgo/internal/infra/config"
	"github.com/APRSCN/aprsgo/internal/infra/logger"
	"github.com/APRSCN/aprsutils/client"
	"github.com/ishidawataru/sctp"
	"go.uber.org/zap"
	"golang.org/x/sys/unix"
)

func requireSCTP(t *testing.T) {
	t.Helper()
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, unix.IPPROTO_SCTP)
	if errors.Is(err, unix.EPROTONOSUPPORT) || errors.Is(err, unix.EAFNOSUPPORT) || errors.Is(err, unix.EPERM) {
		t.Skipf("kernel SCTP unavailable: %v", err)
	}
	if err != nil {
		t.Fatal(err)
	}
	unix.Close(fd)
}

func dialTestSCTP(t *testing.T, addr string) net.Conn {
	t.Helper()
	a, err := sctp.ResolveSCTPAddr("sctp", addr)
	if err != nil {
		t.Fatal(err)
	}
	c, err := sctp.DialSCTP("sctp", nil, a)
	if err != nil {
		t.Fatal(err)
	}
	// The independent library endpoint has no deadlines; the timer bounds failures.
	timer := time.AfterFunc(5*time.Second, func() { c.Close() })
	t.Cleanup(func() { timer.Stop(); c.Close() })
	return c
}

func TestSCTPDeadlinesAndClose(t *testing.T) {
	requireSCTP(t)
	l, err := listenSCTP("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	remote := dialTestSCTP(t, l.Addr().String())
	c, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := c.SetReadDeadline(time.Now().Add(20 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Read(make([]byte, 1)); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("read deadline: %v", err)
	}
	if err := c.SetReadDeadline(time.Time{}); err != nil {
		t.Fatal(err)
	}
	// An incomplete line in a separate unordered SCTP message is discarded
	if _, err := remote.Write([]byte("incomplete")); err != nil {
		t.Fatal(err)
	}
	if _, err := remote.Write([]byte("ab\n")); err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 3)
	if _, err := io.ReadFull(c, b); err != nil || string(b) != "ab\n" {
		t.Fatalf("read after reset: %q %v", b, err)
	}
	large := strings.Repeat("payloa\n", 1200)
	if _, err := io.WriteString(remote, large); err != nil {
		t.Fatal(err)
	}
	var assembled strings.Builder
	for assembled.Len() < len(large) {
		chunk := make([]byte, 127)
		n, err := c.Read(chunk)
		if err != nil {
			t.Fatal(err)
		}
		assembled.Write(chunk[:n])
	}
	if assembled.String() != large {
		t.Fatal("SCTP record truncated across small reads")
	}
	if err := c.SetWriteDeadline(time.Now().Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Write([]byte("blocked")); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("write deadline: %v", err)
	}
	if err := c.SetDeadline(time.Time{}); err != nil {
		t.Fatal(err)
	}
	readDone := make(chan error, 1)
	go func() { _, err := c.Read(b); readDone <- err }()
	c.Close()
	select {
	case err := <-readDone:
		if err == nil {
			t.Fatal("closed read succeeded")
		}
	case <-time.After(time.Second):
		t.Fatal("close did not unblock read")
	}
	acceptDone := make(chan error, 1)
	go func() { _, err := l.Accept(); acceptDone <- err }()
	l.Close()
	select {
	case err := <-acceptDone:
		if err == nil {
			t.Fatal("closed accept succeeded")
		}
	case <-time.After(time.Second):
		t.Fatal("close did not unblock accept")
	}
}

func TestSCTPLoginAndForward(t *testing.T) {
	requireSCTP(t)
	logger.L = zap.NewNop()
	config.Set(testConfig())
	dataplane.Default = dataplane.NewBus(10)
	srv := newTCPServer(client.Fullfeed, nil)
	if err := srv.SetSCTP(); err != nil {
		t.Fatal(err)
	}
	if err := srv.Start("127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	defer srv.Stop()
	login := func(call, pass string) (net.Conn, *bufio.Reader) {
		c := dialTestSCTP(t, srv.listener.Addr().String())
		r := bufio.NewReader(c)
		if line := readLine(t, r, c); !strings.HasPrefix(line, "#") {
			t.Fatal(line)
		}
		if _, err := io.WriteString(c, "user "+call+" pass "+pass+"\r\n"); err != nil {
			t.Fatal(err)
		}
		if line := readLine(t, r, c); !strings.Contains(line, " verified,") {
			t.Fatal(line)
		}
		return c, r
	}
	tx, _ := login("TEST1", "17907")
	_, rx := login("TEST2", "18163")
	// A peer may delay its SACK after reading logresp. Wait until the
	// association is eligible for unordered data, without a fixed sleep.
	for _, session := range srv.sessions() {
		session.mu.Lock()
		peer := session.conn
		session.mu.Unlock()
		stream, ok := peer.(interface{ ReadyForData() (bool, error) })
		if !ok {
			t.Fatal("missing SCTP association")
		}
		deadline := time.Now().Add(2 * time.Second)
		for {
			ready, err := stream.ReadyForData()
			if err != nil {
				t.Fatal(err)
			}
			if ready {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("missing SCTP login acknowledgement")
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	if _, err := io.WriteString(tx, "TEST1>APRS:>sctp integration\r\n"); err != nil {
		t.Fatal(err)
	}
	line, err := rx.ReadString('\n')
	if err != nil || strings.TrimSpace(line) != "TEST1>APRS,TCPIP*,qAC,TESTING:>sctp integration" {
		t.Fatalf("forward: %q %v", line, err)
	}
}
