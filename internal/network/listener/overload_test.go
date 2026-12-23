package listener

import (
	"bufio"
	"crypto/tls"
	"io"
	"net"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/APRSCN/aprsgo/internal/infra/config"
	"github.com/APRSCN/aprsgo/internal/infra/logger"
	"github.com/APRSCN/aprsutils/client"
	"go.uber.org/zap"
)

type recoveringListener struct {
	accepted net.Conn
	stopped  chan struct{}
	calls    atomic.Int32
}

func (l *recoveringListener) Accept() (net.Conn, error) {
	calls := l.calls.Add(1)
	if calls <= 3 {
		return nil, &net.OpError{Op: "accept", Err: syscall.EMFILE}
	}
	if calls == 4 {
		return l.accepted, nil
	}
	<-l.stopped
	return nil, net.ErrClosed
}

func (l *recoveringListener) Addr() net.Addr { return l.accepted.LocalAddr() }
func (l *recoveringListener) Close() error   { close(l.stopped); return nil }

func TestAcceptBacksOffAndRecovers(t *testing.T) {
	logger.L = zap.NewNop()
	config.Set(testConfig())
	synctest.Test(t, func(t *testing.T) {
		server, remote := net.Pipe()
		defer remote.Close()
		l := &recoveringListener{accepted: server, stopped: make(chan struct{})}
		s := newTCPServer(client.Fullfeed, nil)
		s.listener = l
		s.start()
		defer s.Stop()
		synctest.Wait()
		if calls := l.calls.Load(); calls != 1 {
			t.Fatalf("synchronous retries after resource exhaustion: %d calls", calls)
		}
		if err := remote.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
			t.Fatal(err)
		}
		if _, err := bufio.NewReader(remote).ReadString('\n'); err != nil {
			t.Fatalf("cannot accept after recovery: %v", err)
		}
	})
}

func TestFullPortRefusal(t *testing.T) {
	logger.L = zap.NewNop()
	cfg := testConfig()
	cfg.Server.MaxClients = 10
	config.Set(cfg)
	for _, test := range []struct {
		name        string
		tls, binary bool
		want        string
	}{
		{"text", false, false, "# Port full\r\n"},
		{"tls", true, false, ""},
		{"is2", false, true, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				settings := &listenerPort{maxClients: 1, is2: test.binary}
				if test.tls {
					settings.tlsConfig = &tls.Config{MinVersion: tls.VersionTLS12}
				}
				s := newTCPServer(client.Fullfeed, settings)
				s.clients[&clientSession{}] = true
				server, remote := net.Pipe()
				defer remote.Close()
				if err := remote.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
					t.Fatal(err)
				}
				s.wg.Add(1)
				go s.handleClient(server, settings)
				got, err := io.ReadAll(remote)
				if err != nil || string(got) != test.want {
					t.Fatalf("refusal %q, %v", got, err)
				}
				s.wg.Wait()
			})
		})
	}
}
