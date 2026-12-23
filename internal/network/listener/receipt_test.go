package listener

import (
	"net"
	"testing"
	"time"

	"github.com/APRSCN/aprsgo/internal/dataplane"
	"github.com/APRSCN/aprsgo/internal/infra/config"
	"github.com/APRSCN/aprsgo/internal/infra/logger"
	pb "github.com/APRSCN/aprsgo/internal/is2/aprsis2"
	"github.com/APRSCN/aprsutils/client"
	"go.uber.org/zap"
)

func TestRejectedReceiptDoesNotChangeRouting(t *testing.T) {
	logger.L = zap.NewNop()
	cfg := testConfig()
	cfg.Server.ReceivedAgeDrop = true
	config.Set(cfg)
	dataplane.Default = dataplane.NewBus(5)
	s := newTCPServer(client.IGate, nil)
	a, b := net.Pipe()
	defer b.Close()
	c := s.newSession(a, nil)
	defer c.Close()
	c.loggedIn, c.verified, c.callSign = true, true, "RXGATE"
	c.metadata = &pb.ISPacket{ReceivedTime: uint64(time.Now().Add(-time.Minute).UnixMilli())}
	const frame = "RXGATE>APRS:!4903.50N/07201.75W-"
	s.handleAPRSData(c, frame)
	if c.positionKnown || c.heard.Heard("RXGATE") || dataplane.Default.Stats().Uniques != 0 {
		t.Error("stale position entered routing state")
	}
	if c.stats.Snapshot().ReceivedErrors != 1 || s.stats.Snapshot().ReceivedErrors != 1 {
		t.Error("rejection missing from link or port statistics")
	}
	c.metadata = nil
	s.handleAPRSData(c, frame)
	if !c.positionKnown || !c.heard.Heard("RXGATE") || dataplane.Default.Stats().Uniques != 1 {
		t.Fatal("fresh retransmission rejected")
	}
	s.handleAPRSData(c, frame)
	if c.stats.Snapshot().ReceivedDups != 1 || s.stats.Snapshot().ReceivedDups != 1 {
		t.Fatal("duplicate missing from link or port statistics")
	}
}
