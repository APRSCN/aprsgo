package listener

import (
	"bufio"
	"fmt"
	"net"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/APRSCN/aprsgo/internal/dataplane"
	"github.com/APRSCN/aprsgo/internal/infra/config"
	"github.com/APRSCN/aprsgo/internal/infra/logger"
	"github.com/APRSCN/aprsutils"
	"go.uber.org/zap"
)

func initReloadTest(t *testing.T) config.StaticConfig {
	t.Helper()
	Stop()
	logger.L = zap.NewNop()
	dataplane.Default = dataplane.NewBus(100)
	cfg := testConfig()
	cfg.Server.Listeners = []config.ListenerConfig{
		{Name: "first", Protocol: "tcp", Mode: "client", Host: "127.0.0.1", Filter: "p/OLD"},
		{Name: "second", Protocol: "tcp", Mode: "client", Host: "::1"},
	}
	config.Set(cfg)
	if err := Init(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(Stop)
	return cfg
}

func applyListeners(t *testing.T, cfg config.StaticConfig) {
	t.Helper()
	commit, _, err := PrepareReload(cfg)
	if err != nil {
		t.Fatal(err)
	}
	config.Set(cfg)
	commit()
}

func loginReloadClient(t *testing.T, addr, call string) (net.Conn, *bufio.Reader) {
	t.Helper()
	c, err := net.DialTimeout("tcp", addr, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	r := bufio.NewReader(c)
	if got := readLine(t, r, c); !strings.HasPrefix(got, "# ") {
		t.Fatalf("greeting: %q", got)
	}
	_, _ = fmt.Fprintf(c, "user %s pass %d vers test 1\r\n", call, aprsutils.Passcode(call))
	if got := readLine(t, r, c); !strings.Contains(got, " verified,") {
		t.Fatalf("login: %q", got)
	}
	return c, r
}

func pingReloadClient(t *testing.T, c net.Conn, r *bufio.Reader) {
	t.Helper()
	_, _ = fmt.Fprint(c, "# hello\r\n")
	if got := readLine(t, r, c); got != "# pong" {
		t.Fatalf("session not retained: %q", got)
	}
}

func TestReloadHidesConnectedClientImmediately(t *testing.T) {
	cfg := initReloadTest(t)
	old := snapshotListeners()[0]
	client, reader := loginReloadClient(t, old.tcpServer.listener.Addr().String(), "STATION")
	sampleClients()
	if samples := ClientsSnapshot(); len(samples) != 1 || samples[0].Hidden {
		t.Fatalf("missing initial client: %v", samples)
	}
	cfg.Server.Listeners[0].Visible = "hidden"
	applyListeners(t, cfg)
	for _, samples := range [][]ClientSnapshot{ClientsSnapshot(), LiveClients()} {
		if len(samples) != 1 || !samples[0].Hidden {
			t.Errorf("client visibility did not follow the new listener setting: %v", samples)
		}
	}
	pingReloadClient(t, client, reader)
}

func TestReloadReorderRetainsSessionAndListenerSettings(t *testing.T) {
	cfg := initReloadTest(t)
	old := snapshotListeners()
	addr := old[0].tcpServer.listener.Addr().String()
	c, r := loginReloadClient(t, addr, "OLDUSER")
	cfg.Server.Listeners[0].Filter = "p/NEW"
	cfg.Server.Listeners[0], cfg.Server.Listeners[1] = cfg.Server.Listeners[1], cfg.Server.Listeners[0]
	for i := 0; i < 20; i++ {
		applyListeners(t, cfg)
	}
	current := snapshotListeners()
	if current[1].tcpServer != old[0].tcpServer || current[0].tcpServer != old[1].tcpServer {
		t.Fatal("reordered listeners were rebound")
	}
	if current[1].OnlineClient() != 1 || current[0].OnlineClient() != 0 {
		t.Fatal("client counts attributed to wrong listener")
	}
	pingReloadClient(t, c, r)
	newConn, newReader := loginReloadClient(t, addr, "NEWUSER")
	for _, raw := range []string{"NEW1>APRS,qAR,IGATE:>new settings", "OLD1>APRS,qAR,IGATE:>old settings"} {
		dataplane.Default.Publish(parsePkt(t, raw), dataplane.Origin{Kind: dataplane.Upstream})
	}
	if got := readLine(t, r, c); !strings.HasPrefix(got, "OLD1>") {
		t.Fatalf("existing session changed filter: %q", got)
	}
	if got := readLine(t, newReader, newConn); !strings.HasPrefix(got, "NEW1>") {
		t.Fatalf("new session has old filter: %q", got)
	}
}

func TestFailedPreparationKeepsServiceAndReleasesNewSockets(t *testing.T) {
	cfg := initReloadTest(t)
	old := snapshotListeners()
	c, r := loginReloadClient(t, old[0].tcpServer.listener.Addr().String(), "KEPT")
	blocker, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Close()
	reserve, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	reservedAddr := reserve.Addr().String()
	reservedPort := reserve.Addr().(*net.TCPAddr).Port
	_ = reserve.Close()
	cfg.Server.Listeners = append(cfg.Server.Listeners,
		config.ListenerConfig{Name: "prepared", Protocol: "tcp", Mode: "client", Host: "127.0.0.1", Port: reservedPort},
		config.ListenerConfig{Name: "blocked", Protocol: "tcp", Mode: "client", Host: "127.0.0.1", Port: blocker.Addr().(*net.TCPAddr).Port},
	)
	if _, _, err := PrepareReload(cfg); err == nil {
		t.Fatal("occupied address was accepted")
	}
	if snapshotListeners()[0] != old[0] {
		t.Fatal("failed preparation published listeners")
	}
	pingReloadClient(t, c, r)
	rebound, err := net.Listen("tcp", reservedAddr)
	if err != nil {
		t.Fatalf("rollback retained prepared address: %v", err)
	}
	_ = rebound.Close()
}

func TestRemoveListenerReleasesSocketAndSessions(t *testing.T) {
	cfg := initReloadTest(t)
	old := snapshotListeners()
	addr := old[0].tcpServer.listener.Addr().String()
	c, r := loginReloadClient(t, addr, "REMOVED")
	cfg.Server.Listeners = cfg.Server.Listeners[1:]
	applyListeners(t, cfg)
	_ = c.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := r.ReadString('\n'); err == nil {
		t.Fatal("removed listener retained session")
	}
	rebound, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	_ = rebound.Close()
	if GlobalClientCount() != 0 {
		t.Fatal("removed clients retained admission slots")
	}
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(Stop)
	}
	wg.Wait()
}

func TestConfigReloadFailureDoesNotPublishCandidate(t *testing.T) {
	cfg := initReloadTest(t)
	t.Chdir(t.TempDir())
	config.RegisterPrepareHook(PrepareReload)
	originalID := config.Get().Server.ID
	c, r := loginReloadClient(t, snapshotListeners()[0].tcpServer.listener.Addr().String(), "SURVIVE")
	cfg.Server.Listeners[0].Filter = "/x"
	write := func(filter string) {
		t.Helper()
		body := fmt.Sprintf("server:\n  id: CANDIDATE\n  listeners:\n    - name: bad\n      host: 127.0.0.1\n      port: 0\n      protocol: tcp\n      mode: client\n      filter: %q\n", filter)
		if err := os.WriteFile("config.yaml", []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("/x")
	if err := config.Reload(); err == nil {
		t.Fatal("invalid filter accepted")
	}
	if config.Get().Server.ID != originalID {
		t.Fatal("failed reload changed server identity")
	}
	pingReloadClient(t, c, r)
}

func TestReloadUDPReusesSocketAndReleasesRemovedPort(t *testing.T) {
	cfg := initReloadTest(t)
	cfg.Server.Listeners = []config.ListenerConfig{{Name: "submit", Protocol: "udp", Mode: "udpsubmit", Host: "127.0.0.1"}}
	applyListeners(t, cfg)
	old := snapshotListeners()[0].udpServer
	addr := old.conn.LocalAddr().(*net.UDPAddr)
	for range 10 {
		applyListeners(t, cfg)
	}
	if snapshotListeners()[0].udpServer != old {
		t.Fatal("UDP listener rebound")
	}
	ch, unsubscribe := dataplane.Default.Subscribe()
	defer unsubscribe()
	conn, err := net.DialUDP("udp", nil, addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_, err = fmt.Fprintf(conn, "user TEST pass 29939\r\nTEST>APRS:>after reload\r\n")
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-ch:
	case <-time.After(time.Second):
		t.Fatal("UDP listener did not receive after reload")
	}
	cfg.Server.Listeners = nil
	applyListeners(t, cfg)
	rebound, err := net.ListenUDP("udp", addr)
	if err != nil {
		t.Fatal(err)
	}
	_ = rebound.Close()
}
