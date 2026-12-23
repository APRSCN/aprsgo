package listener

import (
	"net"
	"testing"
	"time"

	"github.com/APRSCN/aprsgo/internal/dataplane"
	"github.com/APRSCN/aprsgo/internal/infra/config"
	"github.com/APRSCN/aprsgo/internal/infra/logger"
	"go.uber.org/zap"
)

// TestUDPServerEndToEnd starts the real UDP submit server, sends a
// datagram, and verifies the packet is injected with a qAU construct.
func TestUDPServerEndToEnd(t *testing.T) {
	logger.L = zap.NewNop()
	config.Set(testConfig())
	dataplane.Default = dataplane.NewBus(10)
	ch, unsub := dataplane.Default.Subscribe()
	defer unsub()

	// The server holds this listener directly for ACL and statistics.
	ports = []*listenerPort{{Name: "udp-test", Protocol: "udp", Type: "udpsubmit"}}

	srv := newUDPServer(ports[0])
	if err := srv.Start("127.0.0.1:0"); err != nil {
		t.Fatalf("start udp server: %v", err)
	}
	defer srv.Stop()

	localAddr := srv.conn.LocalAddr().(*net.UDPAddr)

	conn, err := net.Dial("udp", localAddr.String())
	if err != nil {
		t.Fatalf("dial udp: %v", err)
	}
	defer conn.Close()

	datagram := "user TEST pass 29939 vers sw 1.0\r\nTEST>APRS,TCPIP*:>e2e udp\r\n"
	if _, err := conn.Write([]byte(datagram)); err != nil {
		t.Fatalf("write udp: %v", err)
	}

	select {
	case data := <-ch:
		found := false
		for _, hop := range data.Data.Path {
			if hop == "qAU" {
				found = true
			}
		}
		if !found {
			t.Errorf("expected qAU in path, got %v", data.Data.Path)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no packet injected from UDP datagram")
	}
}
