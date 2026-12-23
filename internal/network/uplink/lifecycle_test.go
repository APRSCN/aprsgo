package uplink

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/APRSCN/aprsgo/internal/dataplane"
	"github.com/APRSCN/aprsgo/internal/infra/config"
	"github.com/APRSCN/aprsgo/internal/infra/logger"
	"github.com/APRSCN/aprsutils/client"
	"github.com/APRSCN/aprsutils/parser"
	"go.uber.org/zap"
)

func fakeUpstream(t *testing.T, serve func(net.Conn, *bufio.Reader)) uplinkTarget {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	var conn net.Conn
	wg.Go(func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		mu.Lock()
		conn = c
		mu.Unlock()
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(5 * time.Second))
		r := bufio.NewReader(c)
		if _, err := r.ReadString('\n'); err != nil {
			return
		}
		serve(c, r)
	})
	t.Cleanup(func() {
		_ = ln.Close()
		mu.Lock()
		if conn != nil {
			_ = conn.Close()
		}
		mu.Unlock()
		done := make(chan struct{})
		go func() { wg.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Error("fake upstream failed to stop")
		}
	})
	return uplinkTarget{mode: "full", protocol: "tcp", host: "127.0.0.1", port: ln.Addr().(*net.TCPAddr).Port}
}

func awaitUpstream(t *testing.T, group, server string) *client.Client {
	t.Helper()
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for {
		if c := activeClients()[group]; c != nil && c.Up() && c.ServerID() == server {
			return c
		}
		select {
		case <-timer.C:
			t.Fatalf("upstream %s did not become active", server)
		case <-tick.C:
		}
	}
}

func startGroup(t *testing.T, targets []uplinkTarget) context.CancelFunc {
	t.Helper()
	logger.L = zap.NewNop()
	config.Set(emptyUplinkConfig())
	dataplane.Default = dataplane.NewBus(10)
	ctx, cancel := context.WithCancel(context.Background())
	mgrWG.Add(1)
	go manageGroup(ctx, "test", targets)
	t.Cleanup(func() {
		cancel()
		done := make(chan struct{})
		go func() { mgrWG.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Error("group did not stop")
		}
		if len(activeClients()) != 0 {
			t.Error("active clients remain after group stop")
		}
	})
	return cancel
}

func TestRejectedLoginFallsBackToNextUpstream(t *testing.T) {
	bad := fakeUpstream(t, func(c net.Conn, r *bufio.Reader) {
		_, _ = fmt.Fprint(c, "# logresp TESTING unverified, server BAD\r\n")
		_, _ = io.Copy(io.Discard, r)
	})
	good := fakeUpstream(t, func(c net.Conn, r *bufio.Reader) {
		_, _ = fmt.Fprint(c, "# logresp TESTING verified, server GOOD\r\n")
		_, _ = io.Copy(io.Discard, r)
	})
	startGroup(t, []uplinkTarget{bad, good})
	awaitUpstream(t, "test", "GOOD")
}

func TestRegionalAddressIDRotatesToNextHub(t *testing.T) {
	cfg := emptyUplinkConfig()
	cfg.Tier2 = true
	bad := fakeUpstream(t, func(c net.Conn, r *bufio.Reader) {
		_, _ = fmt.Fprint(c, "# logresp TESTING verified, server 0A000001\r\n")
		_, _ = io.Copy(io.Discard, r)
	})
	good := fakeUpstream(t, func(c net.Conn, r *bufio.Reader) {
		_, _ = fmt.Fprint(c, "# logresp TESTING verified, server GOOD, adjunct\r\n")
		_, _ = io.Copy(io.Discard, r)
	})
	bad.cfg, good.cfg = &cfg, &cfg
	startGroup(t, []uplinkTarget{bad, good})
	awaitUpstream(t, "test", "GOOD")
}

func TestDroppedUpstreamRotatesToAlternate(t *testing.T) {
	first := make(chan net.Conn, 1)
	a := fakeUpstream(t, func(c net.Conn, r *bufio.Reader) {
		_, _ = fmt.Fprint(c, "# logresp TESTING verified, server FIRST\r\n")
		first <- c
		_, _ = io.Copy(io.Discard, r)
	})
	b := fakeUpstream(t, func(c net.Conn, r *bufio.Reader) {
		_, _ = fmt.Fprint(c, "# logresp TESTING verified, server SECOND\r\n")
		_, _ = io.Copy(io.Discard, r)
	})
	startGroup(t, []uplinkTarget{a, b})
	awaitUpstream(t, "test", "FIRST")
	_ = (<-first).Close()
	awaitUpstream(t, "test", "SECOND")
}

func TestStopInterruptsPendingUpstreamLogin(t *testing.T) {
	login := make(chan struct{})
	up := fakeUpstream(t, func(c net.Conn, r *bufio.Reader) { close(login); _, _ = io.Copy(io.Discard, r) })
	logger.L = zap.NewNop()
	config.Set(emptyUplinkConfig())
	armStop()
	mgrWG.Add(1)
	go manageGroup(currentContext(), "test", []uplinkTarget{up})
	t.Cleanup(Stop)
	select {
	case <-login:
	case <-time.After(time.Second):
		t.Fatal("login did not start")
	}
	if len(activeClients()) != 0 {
		t.Fatal("pending login was reported active")
	}
	done := make(chan struct{})
	go func() { Stop(); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Stop waited for the login timeout")
	}
}

func TestReadOnlyUpstreamReceivesButDoesNotUpload(t *testing.T) {
	lines := make(chan string, 1)
	send := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(send) }) }
	defer release()
	up := fakeUpstream(t, func(c net.Conn, r *bufio.Reader) {
		_, _ = fmt.Fprint(c, "# logresp TESTING verified, server READONLY\r\n")
		<-send
		_, _ = fmt.Fprint(c, "SRC>APRS,qAR,IGATE:>downstream\r\n")
		line, _ := r.ReadString('\n')
		lines <- line
		_, _ = io.Copy(io.Discard, r)
	})
	up.mode = "ro"
	startGroup(t, []uplinkTarget{up})
	c := awaitUpstream(t, "test", "READONLY")
	inbound, unsubscribe := dataplane.Default.Subscribe()
	defer unsubscribe()
	release()
	select {
	case item := <-inbound:
		if item.Origin.Kind != dataplane.Upstream {
			t.Fatal("wrong read-only packet origin")
		}
	case <-time.After(time.Second):
		t.Fatal("read-only feed did not reach data plane")
	}
	if c.Mode() != client.ReadOnly {
		t.Fatal("read-only mode was not applied")
	}
	dataplane.Default.Publish(parser.Parsed{Raw: "LOCAL>APRS,qAC,TESTING:>upload"}, dataplane.Origin{Kind: dataplane.Downstream})
	if err := c.SendPacket("# marker"); err != nil {
		t.Fatal(err)
	}
	select {
	case line := <-lines:
		if line != "# marker\r\n" {
			t.Fatalf("business packet escaped: %q", line)
		}
	case <-time.After(time.Second):
		t.Fatal("marker missing")
	}
	if c.GetStats().PacketsReceived != 1 {
		t.Fatal("read-only upstream did not receive packet")
	}
}

func TestSelfUplinkRotatesToDistinctServer(t *testing.T) {
	self := fakeUpstream(t, func(c net.Conn, r *bufio.Reader) {
		_, _ = fmt.Fprint(c, "# logresp TESTING verified, server testing\r\n")
		_, _ = io.Copy(io.Discard, r)
	})
	standby := fakeUpstream(t, func(c net.Conn, r *bufio.Reader) {
		_, _ = fmt.Fprint(c, "# logresp TESTING verified, server OTHER\r\n")
		_, _ = io.Copy(io.Discard, r)
	})
	startGroup(t, []uplinkTarget{self, standby})
	c := awaitUpstream(t, "test", "OTHER")
	if c.LocalAddr() == "" || c.RemoteAddr() == "" {
		t.Error("missing active link addresses")
	}
}

func TestUnrelatedReloadRetainsUplink(t *testing.T) {
	logger.L = zap.NewNop()
	dataplane.Default = dataplane.NewBus(10)
	up := fakeUpstream(t, func(c net.Conn, r *bufio.Reader) {
		_, _ = fmt.Fprint(c, "# logresp TESTING verified, server SOURCE\r\n")
		_, _ = io.Copy(io.Discard, r)
	})
	cfg := emptyUplinkConfig()
	cfg.Server.Passcode = "31421"
	cfg.Server.Uplinks = []config.UplinkConfig{{Name: "source", Host: up.host, Port: up.port, Protocol: up.protocol, Mode: "full"}}
	config.Set(cfg)
	if err := Init(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(Stop)
	initial := awaitUpstream(t, "default", "SOURCE")
	cfg.Server.MaxClients = 200
	cfg.Server.StatsInterval = 5
	commit, _, err := PrepareReload(cfg)
	if err != nil {
		t.Fatal(err)
	}
	commit()
	if got := activeClients()["default"]; got != initial || !initial.Up() {
		t.Error("unrelated reload disconnected a working feed")
	}
	cfg.Server.Uplinks = nil
	commit, _, err = PrepareReload(cfg)
	if err != nil {
		t.Fatal(err)
	}
	commit()
	if len(activeClients()) != 0 || initial.Up() {
		t.Error("removed uplink still connected")
	}
}
