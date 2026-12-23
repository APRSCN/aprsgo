package listener

import (
	"bufio"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/APRSCN/aprsgo/internal/dataplane"
	"github.com/APRSCN/aprsgo/internal/infra/config"
	"github.com/APRSCN/aprsgo/internal/infra/logger"
	"github.com/APRSCN/aprsutils"
	"github.com/APRSCN/aprsutils/client"
	"github.com/APRSCN/aprsutils/filter"
	"github.com/APRSCN/aprsutils/parser"
	"go.uber.org/zap"
)

func TestInvalidFilterPreservesActiveRules(t *testing.T) {
	c := &clientSession{}
	if err := c.setFilter("b/TARGET"); err != nil {
		t.Fatal(err)
	}
	if err := c.setFilter("p/OTHER /x"); err == nil {
		t.Fatal("invalid filter accepted")
	}
	if c.filter != "b/TARGET" || !c.compiledFilter.Match(&parser.Parsed{From: "TARGET"}, nil) {
		t.Fatal("failed update changed the active filter")
	}
}

func TestMalformedFilterDoesNotBlockClientShutdown(t *testing.T) {
	logger.L = zap.NewNop()
	config.Set(testConfig())
	dataplane.Default = dataplane.NewBus(10)
	srv, addr := startTestTCPServer(t, client.IGate)
	t.Cleanup(func() {
		done := make(chan struct{})
		go func() { srv.Stop(); close(done) }()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Error("server shutdown blocked")
		}
	})
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	r := bufio.NewReader(conn)
	_ = readLine(t, r, conn)
	_, _ = fmt.Fprint(conn, "#filter /x\r\n")
	if got := readLine(t, r, conn); got != "# login required" {
		t.Fatalf("unexpected pre-login response: %q", got)
	}
	_, _ = fmt.Fprintf(conn, "user TEST1 pass %d vers test 1 filter b/TARGET\r\n", aprsutils.Passcode("TEST1"))
	if got := readLine(t, r, conn); !strings.HasPrefix(got, "# logresp TEST1 verified,") {
		t.Fatalf("login failed after malformed command: %q", got)
	}
	_, _ = fmt.Fprint(conn, "#filter /x\r\n# hello\r\n")
	if got := readLine(t, r, conn); !strings.HasPrefix(got, "# invalid filter:") {
		t.Fatalf("unexpected filter response: %q", got)
	}
	if got := readLine(t, r, conn); got != "# pong" {
		t.Fatalf("connection stopped processing commands: %q", got)
	}
	_ = conn.Close()
}

func TestDefaultFilterFallsThroughToClientRules(t *testing.T) {
	l := &listenerPort{compiledFilter: filter.Compile("p/DEFAULT -b/BLOCKED")}
	ports = []*listenerPort{l}
	c := &clientSession{server: newTCPServer(client.IGate, l), listenerConfig: l}
	snap := deliverState{compiledFilter: filter.Compile("p/USER -p/DEFAULT b/BLOCKED")}
	for call, want := range map[string]bool{"DEFAULT1": true, "USER1": true, "BLOCKED": false, "OTHER": false} {
		if got := c.passesFilter(&snap, &parser.Parsed{From: call}); got != want {
			t.Errorf("%s: got %v", call, got)
		}
	}
}
