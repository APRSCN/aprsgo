package listener

import (
	"testing"

	"github.com/APRSCN/aprsgo/internal/infra/config"
	"github.com/APRSCN/aprsgo/internal/infra/logger"
	"github.com/APRSCN/aprsutils/client"
	"go.uber.org/zap"
)

func TestStatusSnapshotsCannotMutateLiveState(t *testing.T) {
	logger.L = zap.NewNop()
	config.Set(testConfig())
	srv, addr := startTestTCPServer(t, client.IGate)
	defer srv.Stop()
	conn, _ := loginReloadClient(t, addr, "SNAPSHOT")
	defer conn.Close()
	sampleClients()
	clients := ClientsSnapshot()
	if len(clients) != 1 {
		t.Fatal(clients)
	}
	clients[0].ID = "CHANGED"
	clients[0].Stats.ReceivedPackets = 999
	if got := ClientsSnapshot()[0]; got.ID != "SNAPSHOT" || got.Stats.ReceivedPackets == 999 {
		t.Fatal(got)
	}
	listeners := ListenersSnapshot()
	listeners[0].Name, listeners[0].Filter = "CHANGED", "p/CHANGED"
	listeners[0].Stats.ReceivedPackets = 999
	if got := ListenersSnapshot()[0]; got.Name != "test" || got.Filter != "" || got.Stats.ReceivedPackets == 999 {
		t.Fatal(got)
	}
}
