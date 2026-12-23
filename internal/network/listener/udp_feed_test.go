package listener

import (
	"bufio"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/APRSCN/aprsgo/internal/dataplane"
	"github.com/APRSCN/aprsgo/internal/infra/config"
	"github.com/APRSCN/aprsgo/internal/infra/logger"
	"github.com/APRSCN/aprsutils"
	"github.com/APRSCN/aprsutils/client"
	"go.uber.org/zap"
)

func startUDPFeed(t *testing.T, host string, mode client.Mode) (*tcpServer, *udpServer, config.StaticConfig) {
	t.Helper()
	Stop()
	logger.L = zap.NewNop()
	dataplane.Default = dataplane.NewBus(100)
	cfg := testConfig()
	config.Set(cfg)
	l := &listenerPort{Name: "tcp", Protocol: "tcp", Host: host, Type: string(mode), mode: mode}
	if mode == client.IGate {
		l.Type = "client"
	}
	s := newTCPServer(mode, l)
	l.tcpServer = s
	if err := s.Start(net.JoinHostPort(host, "0")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Stop)
	_, port, err := net.SplitHostPort(s.listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	l.Port, _ = strconv.Atoi(port)
	ul := &listenerPort{Name: "udp", Protocol: "udp", Host: host, Port: l.Port, Type: "client"}
	u := newUDPServer(ul)
	ul.udpServer = u
	if err := u.Start(net.JoinHostPort(host, port)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(u.Stop)
	portsMu.Lock()
	ports = []*listenerPort{l, ul}
	portsMu.Unlock()
	cfg.Server.Listeners = []config.ListenerConfig{
		{Name: l.Name, Protocol: "tcp", Host: host, Port: l.Port, Mode: l.Type},
		{Name: ul.Name, Protocol: "udp", Host: host, Port: l.Port, Mode: "client"},
	}
	config.Set(cfg)
	return s, u, cfg
}

func receiveUDP(t *testing.T, host string) *net.UDPConn {
	t.Helper()
	conn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.ParseIP(host)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func loginUDP(t *testing.T, addr, call string, pass int, receiver *net.UDPConn, filter string) (net.Conn, *bufio.Reader) {
	t.Helper()
	conn, err := net.DialTimeout("tcp", addr, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	r := bufio.NewReader(conn)
	_ = readLine(t, r, conn)
	options := fmt.Sprintf("udp %d", receiver.LocalAddr().(*net.UDPAddr).Port)
	if filter != "" {
		options += " filter " + filter
	}
	_, _ = fmt.Fprintf(conn, "user %s pass %d vers test 1 %s\r\n", call, pass, options)
	if got := readLine(t, r, conn); !strings.HasPrefix(got, "# logresp "+call+" ") {
		t.Fatalf("UDP login failed: %q", got)
	}
	return conn, r
}

func readDatagram(t *testing.T, conn *net.UDPConn) (string, *net.UDPAddr) {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(time.Second))
	buf := make([]byte, 2048)
	n, from, err := conn.ReadFromUDP(buf)
	if err != nil {
		t.Fatal(err)
	}
	return string(buf[:n]), from
}

func awaitCondition(t *testing.T, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatal("condition did not become true")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestUDPDownstreamUsesPairedPortAndKeepsTCPControl(t *testing.T) {
	s, u, _ := startUDPFeed(t, "127.0.0.1", client.Fullfeed)
	addr := s.listener.Addr().String()
	receiver := receiveUDP(t, "127.0.0.1")
	rx, r := loginUDP(t, addr, "N5CAL-2", aprsutils.Passcode("N5CAL-2"), receiver, "")
	tx, _ := loginReloadClient(t, addr, "N5CAL-1")
	const packet = "SRC>DST,qAR,N5CAL-1:udp packet content"
	_, _ = fmt.Fprint(tx, packet+"\r\n")
	got, source := readDatagram(t, receiver)
	if got != packet {
		t.Fatalf("UDP payload = %q", got)
	}
	if source.Port != u.conn.LocalAddr().(*net.UDPAddr).Port || !source.IP.Equal(net.ParseIP("127.0.0.1")) {
		t.Fatalf("wrong UDP source: %s", source)
	}
	pingReloadClient(t, rx, r) // A duplicate TCP business line would precede pong.
	if l := u.owner.Load(); l.OnlineClient() != 1 || l.PeakClient() != 1 {
		t.Fatal("UDP association not counted")
	}
	stats := u.stats.Snapshot()
	if stats.SentPackets != 1 || stats.SentBytes != uint64(len(packet)) {
		t.Fatalf("UDP write accounting: %+v", stats)
	}
}

func TestUnverifiedUDPReceiverUsesAndUpdatesTCPFilter(t *testing.T) {
	s, _, _ := startUDPFeed(t, "127.0.0.1", client.IGate)
	receiver := receiveUDP(t, "127.0.0.1")
	conn, r := loginUDP(t, s.listener.Addr().String(), "RXONLY", -1, receiver, "b/TARGET")
	publish := func(raw string) {
		dataplane.Default.Publish(parsePkt(t, raw), dataplane.Origin{Kind: dataplane.Upstream})
	}
	publish("OTHER>APRS,qAR,IGATE:>ignore")
	publish("TARGET>APRS,qAR,IGATE:>first")
	if raw, _ := readDatagram(t, receiver); !strings.HasPrefix(raw, "TARGET>") {
		t.Fatal(raw)
	}
	_, _ = fmt.Fprint(conn, "#filter b/NEXT\r\n")
	if got := readLine(t, r, conn); got != "# filter b/NEXT active" {
		t.Fatal(got)
	}
	pingReloadClient(t, conn, r)
	publish("TARGET>APRS,qAR,IGATE:>old filter")
	publish("NEXT>APRS,qAR,IGATE:>new filter")
	if raw, _ := readDatagram(t, receiver); !strings.HasPrefix(raw, "NEXT>") {
		t.Fatal(raw)
	}
	pingReloadClient(t, conn, r)
}

func TestUDPDownstreamStopsWithTCPAssociation(t *testing.T) {
	s, u, _ := startUDPFeed(t, "127.0.0.1", client.Fullfeed)
	receiver := receiveUDP(t, "127.0.0.1")
	conn, _ := loginUDP(t, s.listener.Addr().String(), "RXONLY", -1, receiver, "")
	_ = conn.Close()
	awaitCondition(t, func() bool { return s.ClientCount() == 0 })
	u.feedMu.Lock()
	remaining := len(u.feeds)
	u.feedMu.Unlock()
	if remaining != 0 || u.owner.Load().OnlineClient() != 0 {
		t.Fatal("closed TCP association retained")
	}
	dataplane.Default.Publish(parsePkt(t, "SOURCE>APRS,qAR,IGATE:>after disconnect"), dataplane.Origin{Kind: dataplane.Upstream})
	_ = receiver.SetReadDeadline(time.Now().Add(30 * time.Millisecond))
	if _, _, err := receiver.ReadFromUDP(make([]byte, 1024)); err == nil {
		t.Fatal("UDP sent after TCP session ended")
	} else if ne, ok := err.(net.Error); !ok || !ne.Timeout() {
		t.Fatal(err)
	}
}

func TestUDPFeedDoesNotAcceptConnectionlessSubmissions(t *testing.T) {
	_, u, _ := startUDPFeed(t, "127.0.0.1", client.Fullfeed)
	receiver := receiveUDP(t, "127.0.0.1")
	ch, unsubscribe := dataplane.Default.Subscribe()
	defer unsubscribe()
	payload := []byte("user TEST pass 29939\r\nTEST>APRS:>must not inject\r\n")
	_, err := receiver.WriteToUDP(payload, u.conn.LocalAddr().(*net.UDPAddr))
	if err != nil {
		t.Fatal(err)
	}
	awaitCondition(t, func() bool { return u.stats.Snapshot().ReceivedBytes >= uint64(len(payload)) })
	// Wait for a direct call too: both entry paths use the same mode gate.
	u.handleDatagram(string(payload), receiver.LocalAddr().(*net.UDPAddr))
	select {
	case <-ch:
		t.Fatal("downstream socket accepted an upload")
	default:
	}
}

func TestUDPFeedRemovalOrSubmitModeClosesAssociatedTCP(t *testing.T) {
	for _, remove := range []bool{false, true} {
		t.Run(fmt.Sprint("remove=", remove), func(t *testing.T) {
			s, _, cfg := startUDPFeed(t, "127.0.0.1", client.Fullfeed)
			receiver := receiveUDP(t, "127.0.0.1")
			conn, r := loginUDP(t, s.listener.Addr().String(), "RXONLY", -1, receiver, "")
			applyListeners(t, cfg)
			pingReloadClient(t, conn, r)
			if remove {
				cfg.Server.Listeners = cfg.Server.Listeners[:1]
			} else {
				cfg.Server.Listeners[1].Mode = "udpsubmit"
			}
			applyListeners(t, cfg)
			_ = conn.SetReadDeadline(time.Now().Add(time.Second))
			if _, err := r.ReadString('\n'); err == nil {
				t.Fatal("removed sidechannel retained association")
			} else if ne, ok := err.(net.Error); ok && ne.Timeout() {
				t.Fatal("association did not close")
			}
		})
	}
}

func TestUDPDownstreamIPv6(t *testing.T) {
	probe, err := net.Listen("tcp6", "[::1]:0")
	if err != nil {
		t.Skip("IPv6 loopback unavailable")
	}
	_ = probe.Close()
	s, u, _ := startUDPFeed(t, "::1", client.Fullfeed)
	receiver := receiveUDP(t, "::1")
	conn, r := loginUDP(t, s.listener.Addr().String(), "IPV6RX", -1, receiver, "")
	const packet = "SOURCE>APRS,qAR,IGATE:>IPv6"
	dataplane.Default.Publish(parsePkt(t, packet), dataplane.Origin{Kind: dataplane.Upstream})
	got, source := readDatagram(t, receiver)
	if got != packet || source.Port != u.conn.LocalAddr().(*net.UDPAddr).Port || !source.IP.Equal(net.IPv6loopback) {
		t.Fatalf("IPv6 UDP got %q from %v", got, source)
	}
	pingReloadClient(t, conn, r)
}

func TestMissingOrSubmitUDPPortFallsBackToTCP(t *testing.T) {
	for _, remove := range []bool{false, true} {
		t.Run(fmt.Sprint("remove=", remove), func(t *testing.T) {
			s, _, cfg := startUDPFeed(t, "127.0.0.1", client.Fullfeed)
			if remove {
				cfg.Server.Listeners = cfg.Server.Listeners[:1]
			} else {
				cfg.Server.Listeners[1].Mode = "udpsubmit"
			}
			applyListeners(t, cfg)
			receiver := receiveUDP(t, "127.0.0.1")
			conn, err := net.DialTimeout("tcp", s.listener.Addr().String(), time.Second)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			r := bufio.NewReader(conn)
			_ = readLine(t, r, conn)
			_, _ = fmt.Fprintf(conn, "user TEST pass 29939 udp %d\r\n", receiver.LocalAddr().(*net.UDPAddr).Port)
			if line := readLine(t, r, conn); line != "# No UDP service available on this port" {
				t.Fatal(line)
			}
			if line := readLine(t, r, conn); !strings.HasPrefix(line, "# logresp TEST verified,") {
				t.Fatal(line)
			}
			const raw = "SOURCE>APRS,qAR,IGATE:>fallback"
			dataplane.Default.Publish(parsePkt(t, raw), dataplane.Origin{Kind: dataplane.Upstream})
			if got := readLine(t, r, conn); got != raw {
				t.Fatal(got)
			}
		})
	}
}

func TestUDPLoginPortValidationAndSubmitRejection(t *testing.T) {
	for _, port := range []string{"", "0", "1023", "65536", "-1", "+1234", "1234junk", "192.0.2.1:1234", "1234 udp 1235"} {
		if _, err := parseLogin("user TEST pass 29939 udp " + port); err == nil {
			t.Errorf("accepted UDP target %q", port)
		}
	}
	for _, port := range []string{"1024", "65535"} {
		r, err := parseLogin("user TEST UDP " + port + " pass 29939 vers test 1 filter b/TARGET")
		if err != nil || !r.verified() || r.filter != "b/TARGET" {
			t.Fatalf("valid UDP login: %+v, %v", r, err)
		}
	}
	if _, _, ok := parseLoginLine("user TEST pass 29939 udp 12345"); ok {
		t.Fatal("submit envelope accepted a downstream option")
	}
}

func TestUDPDownstreamIPv4OnDualStackSocket(t *testing.T) {
	probe, err := net.Listen("tcp6", "[::1]:0")
	if err != nil {
		t.Skip("IPv6 unavailable")
	}
	_ = probe.Close()
	s, _, _ := startUDPFeed(t, "::", client.Fullfeed)
	_, port, _ := net.SplitHostPort(s.listener.Addr().String())
	receiver := receiveUDP(t, "127.0.0.1")
	conn, r := loginUDP(t, net.JoinHostPort("127.0.0.1", port), "IPV4RX", -1, receiver, "")
	const raw = "SOURCE>APRS,qAR,IGATE:>mapped IPv4"
	dataplane.Default.Publish(parsePkt(t, raw), dataplane.Origin{Kind: dataplane.Upstream})
	if got, _ := readDatagram(t, receiver); got != raw {
		t.Fatal(got)
	}
	pingReloadClient(t, conn, r)
}

func TestOversizedUDPSubmitDoesNotInjectTruncatedPrefix(t *testing.T) {
	_, u, cfg := startUDPFeed(t, "127.0.0.1", client.Fullfeed)
	cfg.Server.Listeners[1].Mode = "udpsubmit"
	applyListeners(t, cfg)
	receiver := receiveUDP(t, "127.0.0.1")
	ch, unsubscribe := dataplane.Default.Subscribe()
	defer unsubscribe()
	payload := []byte("user TEST pass 29939\r\nTEST>APRS:>valid first frame\r\n" + strings.Repeat("x", maxUDPDatagram))
	_, err := receiver.WriteToUDP(payload, u.conn.LocalAddr().(*net.UDPAddr))
	if err != nil {
		t.Fatal(err)
	}
	awaitCondition(t, func() bool { return u.stats.Snapshot().ReceivedErrors > 0 })
	select {
	case <-ch:
		t.Fatal("oversized datagram injected its valid prefix")
	default:
	}
}

func TestUDPFeedConcurrentShutdown(t *testing.T) {
	s, u, _ := startUDPFeed(t, "127.0.0.1", client.Fullfeed)
	receiver := receiveUDP(t, "127.0.0.1")
	var connections []net.Conn
	for i := 0; i < 8; i++ {
		c, _ := loginUDP(t, s.listener.Addr().String(), fmt.Sprintf("RX%d", i), -1, receiver, "")
		connections = append(connections, c)
	}
	var wg sync.WaitGroup
	wg.Go(func() {
		for i := 0; i < 64; i++ {
			raw := fmt.Sprintf("SOURCE>APRS,qAR,IGATE:>concurrent %d", i)
			dataplane.Default.Publish(parsePkt(t, raw), dataplane.Origin{Kind: dataplane.Upstream})
		}
	})
	wg.Go(s.Stop)
	wg.Go(u.Stop)
	for _, c := range connections {
		wg.Go(func() { _ = c.Close() })
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("UDP feed shutdown blocked")
	}
	u.feedMu.Lock()
	remaining := len(u.feeds)
	u.feedMu.Unlock()
	if remaining != 0 || s.ClientCount() != 0 {
		t.Fatal("shutdown retained sessions")
	}
}
