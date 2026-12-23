package listener

import (
	"bufio"
	"fmt"
	"net"
	"strings"
	"testing"

	"github.com/APRSCN/aprsgo/internal/dataplane"
	"github.com/APRSCN/aprsgo/internal/infra/config"
	"github.com/APRSCN/aprsgo/internal/infra/logger"
	"github.com/APRSCN/aprsgo/internal/pkg/historydb"
	"github.com/APRSCN/aprsutils/client"
	"go.uber.org/zap"
)

func TestUnverifiedOwnPositionEnablesMyRangeWithoutRelay(t *testing.T) {
	logger.L = zap.NewNop()
	cfg := testConfig()
	cfg.Server.DisallowUnverified = true
	config.Set(cfg)
	dataplane.Default = dataplane.NewBus(10)
	ch, unsub := dataplane.Default.Subscribe()
	defer unsub()
	srv, addr := startTestTCPServer(t, client.IGate)
	defer srv.Stop()
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	r := bufio.NewReader(c)
	_ = readLine(t, r, c)
	_, _ = fmt.Fprint(c, "user UNV1 pass -1 filter m/10\r\n")
	if got := readLine(t, r, c); got != "# logresp UNV1 unverified, server TESTING" {
		t.Fatal(got)
	}
	_, _ = fmt.Fprint(c, "UNV1>APRS:!4903.50N/07201.75W-\r\n# hello\r\n")
	if got := readLine(t, r, c); got != "# pong" {
		t.Fatal(got)
	}
	select {
	case item := <-ch:
		t.Fatalf("unverified position relayed: %+v", item)
	default:
	}
	if _, _, ok := historydb.Positions.Get("UNV1"); ok {
		t.Fatal("unverified position entered shared history")
	}
	p := parsePkt(t, "NEAR>APRS,qAR,IGATE:!4903.51N/07201.76W-")
	dataplane.Default.Publish(p, dataplane.Origin{Kind: dataplane.Upstream})
	if got := readLine(t, r, c); !strings.HasPrefix(got, "NEAR>APRS,") {
		t.Fatalf("m/ did not use own position: %q", got)
	}
}
