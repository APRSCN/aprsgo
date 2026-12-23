//go:build unix

package upgrade

import (
	"errors"
	"net"
	"os"
	"sync"
	"testing"

	"golang.org/x/sys/unix"
)

// resetState clears the package registries between tests.
func resetState(t *testing.T) {
	t.Helper()
	mu.Lock()
	registered = make(map[string][]socketFile)
	order = nil
	mu.Unlock()
	inheritOnce = sync.Once{}
	inheritedMap = nil
	_ = os.Unsetenv(envFDList)
}

func TestDuplicateSocketRemainsNonblocking(t *testing.T) {
	resetState(t)
	l, err := ListenTCP("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	owner := l.(*managedListener).StreamListener
	dup, err := DuplicateSocket(owner)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := unix.FcntlInt(dup.Fd(), unix.F_GETFD, 0); err != nil {
		t.Fatal(err)
	}
	if err := dup.Close(); err != nil {
		t.Fatal(err)
	}
	raw, err := owner.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	var flags int
	var flagErr error
	if err := raw.Control(func(fd uintptr) {
		flags, flagErr = unix.FcntlInt(fd, unix.F_GETFL, 0)
	}); err != nil {
		t.Fatal(err)
	}
	if flagErr != nil || flags&unix.O_NONBLOCK == 0 {
		t.Fatalf("socket cannot resume polling after rollback: flags=%d err=%v", flags, flagErr)
	}
}

func TestListenTCPFreshBindAndRegister(t *testing.T) {
	resetState(t)

	const addr = "127.0.0.1:0"
	l, err := ListenTCP(addr)
	if err != nil {
		t.Fatalf("ListenTCP: %v", err)
	}
	defer l.Close()

	// Registration is keyed by the configured address string (stable across
	// parent and child), not the resolved port.
	key := tcpKey(addr)
	mu.Lock()
	_, ok := registered[key]
	n := len(order)
	mu.Unlock()
	if !ok {
		t.Errorf("listener was not registered under %q", key)
	}
	if n != 1 {
		t.Errorf("registration order length = %d, want 1", n)
	}
}

func TestListenUDPFreshBindAndRegister(t *testing.T) {
	resetState(t)

	const addr = "127.0.0.1:0"
	c, err := ListenUDP(addr)
	if err != nil {
		t.Fatalf("ListenUDP: %v", err)
	}
	defer c.Close()

	key := udpKey(addr)
	mu.Lock()
	_, ok := registered[key]
	mu.Unlock()
	if !ok {
		t.Errorf("UDP listener was not registered under %q", key)
	}
}

// A TCP socket presented as an inherited file descriptor must be adopted by
// ListenTCP for the matching address instead of binding fresh.
func TestListenTCPAdoptsInherited(t *testing.T) {
	resetState(t)

	// Bind a real listener to stand in for the parent's socket.
	parent, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("parent listen: %v", err)
	}
	defer parent.Close()
	addr := parent.Addr().String()

	tl := parent.(*net.TCPListener)
	f, err := tl.File()
	if err != nil {
		t.Fatalf("listener File: %v", err)
	}
	defer f.Close()

	// Present the file as the single inherited socket: install it directly into
	// the inherited map under the matching key and mark the one-time parse as
	// already done so adoptListener uses our map.
	inheritedMap = map[string]*os.File{tcpKey(addr): f}
	inheritOnce.Do(func() {})

	got, err := ListenTCP(addr)
	if err != nil {
		t.Fatalf("ListenTCP adopt: %v", err)
	}
	defer got.Close()

	if got.Addr().String() != addr {
		t.Errorf("adopted listener addr = %q, want %q", got.Addr().String(), addr)
	}
}

func TestClosedSocketsReleasePortsAndRegistration(t *testing.T) {
	resetState(t)
	for i := 0; i < 30; i++ {
		tcp, err := ListenTCP("127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		addr := tcp.Addr().String()
		if err := tcp.Close(); err != nil {
			t.Fatal(err)
		}
		rebound, err := net.Listen("tcp", addr)
		if err != nil {
			t.Fatalf("closed TCP socket retained %s: %v", addr, err)
		}
		_ = rebound.Close()
		udp, err := ListenUDP("127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		udpAddr := udp.LocalAddr().(*net.UDPAddr)
		_ = udp.Close()
		reboundUDP, err := net.ListenUDP("udp", udpAddr)
		if err != nil {
			t.Fatalf("closed UDP socket retained %s: %v", udpAddr, err)
		}
		_ = reboundUDP.Close()
	}
	mu.Lock()
	defer mu.Unlock()
	if len(registered) != 0 || len(order) != 0 {
		t.Fatal("closed sockets retained in handoff registry")
	}
}

func TestInheritedDescriptorConsumedAndClosed(t *testing.T) {
	resetState(t)
	parent, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.ParseIP("127.0.0.1")})
	if err != nil {
		t.Fatal(err)
	}
	defer parent.Close()
	f, err := parent.File()
	if err != nil {
		t.Fatal(err)
	}
	addr := parent.Addr().String()
	inheritedMap = map[string]*os.File{tcpKey(addr): f}
	inheritOnce.Do(func() {})
	child, err := ListenTCP(addr)
	if err != nil {
		t.Fatal(err)
	}
	defer child.Close()
	if _, err := f.Stat(); !os.IsNotExist(err) && !errors.Is(err, os.ErrClosed) {
		t.Fatalf("inherited descriptor not closed: %v", err)
	}
	if len(inheritedMap) != 0 {
		t.Fatal("inherited descriptor may be adopted twice")
	}
	_ = parent.Close()
	_ = child.Close()
	rebound, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	_ = rebound.Close()
}

func TestHandoffSnapshotOwnsOnlyTemporaryDuplicates(t *testing.T) {
	resetState(t)
	listener, err := ListenTCP("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	addr := listener.Addr().String()
	keys, files, err := duplicateSockets()
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) != 1 || len(files) != 1 {
		t.Fatal("missing handoff descriptor")
	}
	_ = listener.Close()
	closeFiles(files)
	rebound, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	_ = rebound.Close()
}
