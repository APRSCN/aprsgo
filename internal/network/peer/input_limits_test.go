package peer

import (
	"errors"
	"io"
	"net"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/APRSCN/aprsgo/internal/dataplane"
	"github.com/APRSCN/aprsgo/internal/infra/config"
	"github.com/APRSCN/aprsgo/internal/infra/logger"
	"github.com/APRSCN/aprsutils/wire"
	"go.uber.org/zap"
)

func TestOverlongPeerLineClosesConnection(t *testing.T) {
	local, remote := net.Pipe()
	defer remote.Close()
	p := &remotePeer{}
	p.addConn(local)
	m := &groupManager{}
	done := make(chan struct{})
	go func() { m.tcpReadConn(local, p); close(done) }()
	_ = remote.SetDeadline(time.Now().Add(2 * time.Second))
	_, _ = io.WriteString(remote, strings.Repeat("x", wire.MaxPacketLength+1))
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("peer input handler did not stop")
	}
	if _, err := remote.Write([]byte("x")); err == nil {
		t.Fatal("peer connection remained open")
	}
}

func TestOversizedDatagramDoesNotInjectPrefix(t *testing.T) {
	logger.L = zap.NewNop()
	config.Set(testConfig())
	dataplane.Default = dataplane.NewBus(16)
	ch, unsub := dataplane.Default.Subscribe()
	defer unsub()
	fake, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.ParseIP("127.0.0.1")})
	if err != nil {
		t.Fatal(err)
	}
	defer fake.Close()
	m := newManager(t, fake.LocalAddr().(*net.UDPAddr))
	defer m.shutdown()
	send := func(payload string) {
		t.Helper()
		addr := m.udpConn.LocalAddr().(*net.UDPAddr)
		_, err := fake.WriteToUDP([]byte(payload), addr)
		// BSD kernels may limit individual UDP writes well below 65507
		if errors.Is(err, syscall.EMSGSIZE) && len(payload) > 2*maxPeerDatagram {
			_, err = fake.WriteToUDP([]byte(payload[:2*maxPeerDatagram]), addr)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	prefix := "SRC>DST,qAR,IGATE:>must not escape oversized datagram\r\n"
	for _, size := range []int{maxPeerDatagram + 1, 65507} {
		send(prefix + "#" + strings.Repeat("x", size-len(prefix)-1))
	}
	// The exact datagram boundary remains valid; preserve payload whitespace.
	marker := "SRC>DST,qAR,IGATE:>boundary marker  "
	send("#" + strings.Repeat("x", maxPeerDatagram-len(marker)-5) + "\r\n" + marker + "\r\n")
	select {
	case item := <-ch:
		if item.Data.Raw != marker {
			t.Fatalf("unexpected packet %q; oversized prefix or payload mutation", item.Data.Raw)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("boundary datagram was not processed")
	}
	if got := m.peers[0].counters.Snapshot().ReceivedErrors; got != 2 {
		t.Fatalf("oversize errors = %d, want 2", got)
	}
}
