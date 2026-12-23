package listener

import (
	"strings"
	"testing"

	"github.com/APRSCN/aprsgo/internal/dataplane"
	"github.com/APRSCN/aprsgo/internal/infra/config"
	"github.com/APRSCN/aprsgo/internal/infra/logger"
	"github.com/APRSCN/aprsutils/client"
	"github.com/APRSCN/aprsutils/parser"
	"github.com/APRSCN/aprsutils/wire"
	"go.uber.org/zap"
)

func TestDupeFeedOnlyDuplicatesWithTabPrefix(t *testing.T) {
	logger.L = zap.NewNop()
	config.Set(testConfig())
	dataplane.Default = dataplane.NewBus(10)
	normal, addr := startTestTCPServer(t, client.Fullfeed)
	defer normal.Stop()
	nc, nr := loginReloadClient(t, addr, "RX")
	defer nc.Close()
	l := &listenerPort{mode: client.Fullfeed, dupefeed: true}
	dupes := newTCPServer(client.Fullfeed, l)
	if err := dupes.Start("127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	defer dupes.Stop()
	dc, dr := loginReloadClient(t, dupes.listener.Addr().String(), "DUPS")
	defer dc.Close()

	// A duplicate-only sentinel proves earlier unique frames were not queued;
	// no timing-based assertion of absence is needed.
	prefix := "SRC>DST,qAR,IGATE:>"
	for _, raw := range []string{prefix + strings.Repeat("x", wire.MaxPacketLength-len(prefix)), prefix + "sentinel"} {
		p, err := parser.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		origin := dataplane.Origin{Kind: dataplane.Peer, Name: "SRV1"}
		first, err1 := dataplane.Default.Publish(p, origin)
		second, err2 := dataplane.Default.Publish(p, origin)
		if !first || second || err1 != nil || err2 != nil {
			t.Fatal("expected one unique and one duplicate")
		}
		if got := readLine(t, nr, nc); got != raw {
			t.Fatalf("fullfeed got %q, want %q", got, raw)
		}
		if got := readLine(t, dr, dc); got != "dup\t"+raw {
			t.Fatalf("dupefeed got %q, want TAB-prefixed duplicate", got)
		}
	}
}
