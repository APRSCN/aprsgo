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

func TestGroupStatusKeepsTrafficSeparateAndCountsWireBytes(t *testing.T) {
	logger.L = zap.NewNop()
	config.Set(emptyUplinkConfig())
	dataplane.Default = dataplane.NewBus(10)
	groupsMu.Lock()
	groups = make(map[string]*groupStatus)
	groupsMu.Unlock()
	inbound, unsub := dataplane.Default.Subscribe()
	defer unsub()
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	defer func() { cancel(); wg.Wait() }()
	for _, name := range []string{"alpha", "beta"} {
		g := registerGroup(name)
		banner := "# logresp TESTING verified, server " + name + "\n"
		packet := name + ">APRS,qAR,IGATE:>hello\r\n"
		up := fakeUpstream(t, func(c net.Conn, r *bufio.Reader) {
			_, _ = fmt.Fprint(c, banner+packet)
			_, _ = io.Copy(io.Discard, r)
		})
		wg.Go(func() { tryUplink(ctx, g, up) })
	}
	for range 2 {
		select {
		case <-inbound:
		case <-time.After(time.Second):
			t.Fatal("packet missing")
		}
	}
	a := awaitUpstream(t, "alpha", "alpha")
	awaitUpstream(t, "beta", "beta")
	for _, info := range List() {
		wantRX := len("# logresp TESTING verified, server " + info.Group + "\n" + info.Group + ">APRS,qAR,IGATE:>hello\r\n")
		if !info.Up || info.State != "up" || info.Stats.ReceivedPackets != 1 || info.Stats.ReceivedBytes != uint64(wantRX) || info.LastRX.IsZero() {
			t.Fatalf("group traffic mixed: %+v", info)
		}
	}
	a.Close()
	a.Wait()
	for _, info := range List() {
		if info.Group == "alpha" && info.Up {
			t.Fatal("closed link reported up")
		}
		if info.Group == "beta" && !info.Up {
			t.Fatal("closing alpha changed beta")
		}
	}
}

func TestUplinkOverflowCancelsConnection(t *testing.T) {
	up := fakeUpstream(t, func(c net.Conn, r *bufio.Reader) {
		_, _ = fmt.Fprint(c, "# logresp TESTING verified, server SLOW\r\n")
		_, _ = io.Copy(io.Discard, r)
	})
	c := client.NewClient("TESTING", "123", client.Fullfeed, client.TCP, up.host, up.port, client.WithRetryTimes(0))
	defer c.Close()
	if err := c.Connect(); err != nil {
		t.Fatal(err)
	}
	g := &groupStatus{name: "overflow"}
	bus := dataplane.NewBus(1)
	sub := bus.SubscribeWithOptions(dataplane.SubscriptionOptions{Policy: dataplane.Disconnect, Feed: dataplane.RelayPackets})
	defer sub.Stop()
	done := make(chan struct{})
	go func() { g.watchQueue(c, sub); c.Wait(); close(done) }()
	for _, raw := range []string{"SRC>APRS:>one", "SRC>APRS:>two"} {
		bus.Publish(parser.Parsed{Raw: raw}, dataplane.Origin{Kind: dataplane.Downstream})
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("overflow did not end link")
	}
	if c.Up() || g.lastError != dataplane.ErrOverflow.Error() || sub.Stats().Dropped != 1 {
		t.Fatal(g.lastError, sub.Stats())
	}
}
