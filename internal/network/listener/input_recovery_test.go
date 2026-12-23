package listener

import (
	"fmt"
	"strings"
	"testing"

	"github.com/APRSCN/aprsgo/internal/dataplane"
	"github.com/APRSCN/aprsgo/internal/infra/config"
	"github.com/APRSCN/aprsgo/internal/infra/logger"
	"github.com/APRSCN/aprsutils/client"
	"github.com/APRSCN/aprsutils/filter"
	"go.uber.org/zap"
)

func TestNULPacketDropsWithoutLosingNextPacket(t *testing.T) {
	logger.L = zap.NewNop()
	config.Set(testConfig())
	dataplane.Default = dataplane.NewBus(20)
	srv, addr := startTestTCPServer(t, client.Fullfeed)
	defer srv.Stop()
	tx, tr := loginReloadClient(t, addr, "TX")
	rx, rr := loginReloadClient(t, addr, "RX")
	for i, ending := range []string{"\r\n", "\n", "\r"} {
		_, _ = fmt.Fprintf(tx, "BAD\x00INJECT>APRS:>forbidden%sGOOD>APRS:>sentinel%d%s", ending, i, ending)
		want := fmt.Sprintf("GOOD>APRS,qAS,TX:>sentinel%d", i)
		if got := readLine(t, rr, rx); got != want {
			t.Fatalf("NUL input leaked or lost synchronization: %q", got)
		}
	}
	pingReloadClient(t, tx, tr)
}

func TestFilterQuotaRejectsUpdateAndRetainsActiveRule(t *testing.T) {
	logger.L = zap.NewNop()
	config.Set(testConfig())
	dataplane.Default = dataplane.NewBus(20)
	srv, addr := startTestTCPServer(t, client.IGate)
	defer srv.Stop()
	rx, rr := loginReloadClient(t, addr, "RX")
	_, _ = fmt.Fprint(rx, "#filter b/KEEP\r\n")
	if got := readLine(t, rr, rx); got != "# filter b/KEEP active" {
		t.Fatal(got)
	}
	for i, rule := range []string{
		strings.TrimSpace(strings.Repeat("b/OTHER ", filter.MaxSpecs+1)),
		"b/" + strings.Repeat("X", filter.MaxLength-1),
	} {
		_, _ = fmt.Fprintf(rx, "#filter %s\r\n", rule)
		if got := readLine(t, rr, rx); !strings.HasPrefix(got, "# invalid filter:") {
			t.Fatal(got)
		}
		raw := fmt.Sprintf("KEEP>APRS,qAR,GATE:>still-active-%d", i)
		dataplane.Default.Publish(parsePkt(t, raw), dataplane.Origin{Kind: dataplane.Upstream})
		if got := readLine(t, rr, rx); got != raw {
			t.Fatal(got)
		}
	}
}
