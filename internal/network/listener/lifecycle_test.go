package listener

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/APRSCN/aprsgo/internal/metrics"

	"github.com/APRSCN/aprsgo/internal/dataplane"
	"github.com/APRSCN/aprsgo/internal/infra/config"
	"github.com/APRSCN/aprsgo/internal/infra/logger"
	"github.com/APRSCN/aprsutils/client"
	"github.com/APRSCN/aprsutils/wire"
	"go.uber.org/zap"
)

func TestSendCloseConcurrent(t *testing.T) {
	for range 20 {
		c := &clientSession{
			sendCh: make(chan *outputLine, 128), stats: new(metrics.Counters),
			server: newTCPServer(client.Fullfeed, nil),
		}
		start := make(chan struct{})
		var wg sync.WaitGroup
		for range 8 {
			wg.Go(func() {
				<-start
				for range 200 {
					_ = c.Send("SRC>APRS:>test")
				}
			})
		}
		wg.Go(func() { <-start; c.Close() })
		close(start)
		wg.Wait()
		c.Close()
		if err := c.Send("after close"); err == nil {
			t.Fatal("send after close succeeded")
		}
	}
}

func TestGlobalConnectionAdmission(t *testing.T) {
	if n := GlobalClientCount(); n != 0 {
		t.Fatalf("starting count = %d", n)
	}
	cfg := testConfig()
	cfg.Server.MaxClients = 7
	config.Set(cfg)
	servers := make([]*tcpServer, 8)
	for i := range servers {
		servers[i] = newTCPServer(client.Fullfeed, nil)
	}
	start := make(chan struct{})
	release := make(chan struct{})
	var admitted atomic.Int64
	var ready, done sync.WaitGroup
	for i := range 128 {
		ready.Add(1)
		done.Go(func() {
			<-start
			s := servers[i%len(servers)]
			c := &clientSession{}
			ok := s.register(c) == nil
			if ok {
				admitted.Add(1)
			}
			ready.Done()
			<-release
			if ok {
				s.unregister(c)
			}
		})
	}
	close(start)
	ready.Wait()
	if n := admitted.Load(); n != 7 || GlobalClientCount() != 7 {
		t.Errorf("admitted = %d, global = %d", n, GlobalClientCount())
	}
	close(release)
	done.Wait()
	if n := GlobalClientCount(); n != 0 {
		t.Errorf("leaked %d reservations", n)
	}
}

func TestServerStopConcurrentWithAccept(t *testing.T) {
	logger.L = zap.NewNop()
	config.Set(testConfig())
	dataplane.Default = dataplane.NewBus(10)
	srv, addr := startTestTCPServer(t, client.Fullfeed)
	var dialers sync.WaitGroup
	for range 32 {
		dialers.Go(func() {
			c, err := net.DialTimeout("tcp", addr, time.Second)
			if err != nil {
				return
			}
			defer c.Close()
			_ = c.SetDeadline(time.Now().Add(2 * time.Second))
			_, _ = fmt.Fprint(c, "user TEST pass -1\r\n")
			_, _ = io.Copy(io.Discard, c)
		})
	}
	stopped := make(chan struct{})
	go func() {
		var stoppers sync.WaitGroup
		for range 3 {
			stoppers.Go(srv.Stop)
		}
		stoppers.Wait()
		close(stopped)
	}()
	select {
	case <-stopped:
	case <-time.After(4 * time.Second):
		t.Fatal("concurrent stop blocked")
	}
	dialers.Wait()
	if n := GlobalClientCount(); n != 0 {
		t.Fatalf("clients remain after Stop: %d", n)
	}
	if srv.register(&clientSession{}) == nil {
		t.Fatal("stopped server admitted client")
	}
}

func TestTCPOverlongLineClosesConnection(t *testing.T) {
	logger.L = zap.NewNop()
	config.Set(testConfig())
	dataplane.Default = dataplane.NewBus(10)
	srv, addr := startTestTCPServer(t, client.Fullfeed)
	defer srv.Stop()
	for _, input := range []string{
		strings.Repeat("x", wire.MaxCommandLength+1),
		"SRC>APRS:>" + strings.Repeat("x", wire.MaxPacketLength) + "\r\n",
	} {
		conn, err := net.Dial("tcp", addr)
		if err != nil {
			t.Fatal(err)
		}
		r := bufio.NewReader(conn)
		_ = readLine(t, r, conn)
		_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
		_, _ = io.WriteString(conn, input)
		_, err = r.ReadByte()
		_ = conn.Close()
		if err == nil {
			t.Fatal("oversized input was accepted")
		}
		if ne, ok := err.(net.Error); ok && ne.Timeout() {
			t.Fatal("oversized input did not close connection")
		}
	}
}
