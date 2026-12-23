//go:build unix

package upgrade

import (
	"fmt"
	"net"
	"os"
	"slices"
	"strings"
	"sync"
	"syscall"

	"golang.org/x/sys/unix"
)

type socketFile = syscall.Conn

// DuplicateSocket returns an independent close-on-exec descriptor. Using
// net.TCPConn.File followed by File.Fd can put the shared socket into blocking
// mode, breaking deadlines on the original if a replacement fails to start.
func DuplicateSocket(owner syscall.Conn) (*os.File, error) {
	raw, err := owner.SyscallConn()
	if err != nil {
		return nil, err
	}
	var duplicate int
	var dupErr error
	if err := raw.Control(func(fd uintptr) {
		duplicate, dupErr = unix.FcntlInt(fd, unix.F_DUPFD_CLOEXEC, 3)
	}); err != nil {
		return nil, err
	}
	if dupErr != nil {
		return nil, os.NewSyscallError("fcntl", dupErr)
	}
	return os.NewFile(uintptr(duplicate), "handoff-socket"), nil
}

// Keep socket owners, not duplicated FDs. Duplicates exist only while spawning
// a child; closing a listener therefore releases its port immediately.
var (
	mu           sync.Mutex
	registered   = make(map[string][]socketFile)
	order        []string
	inheritOnce  sync.Once
	inheritedMap map[string]*os.File
)

func parseInherited() {
	inheritOnce.Do(func() {
		inheritedMap = make(map[string]*os.File)
		if spec := os.Getenv(envFDList); spec != "" {
			for i, key := range strings.Split(spec, ",") {
				if key != "" {
					inheritedMap[key] = os.NewFile(uintptr(3+i), key)
				}
			}
		}
	})
}

func takeInherited(key string) *os.File {
	mu.Lock()
	defer mu.Unlock()
	parseInherited()
	f := inheritedMap[key]
	delete(inheritedMap, key)
	return f
}

func supported() bool { return true }

func registerSocket(key string, socket socketFile) func() {
	mu.Lock()
	defer mu.Unlock()
	if _, ok := registered[key]; !ok {
		order = append(order, key)
	}
	registered[key] = append(registered[key], socket)
	return func() {
		mu.Lock()
		defer mu.Unlock()
		owners := slices.DeleteFunc(registered[key], func(owner socketFile) bool { return owner == socket })
		if len(owners) == 0 {
			delete(registered, key)
			order = slices.DeleteFunc(order, func(k string) bool { return k == key })
		} else {
			registered[key] = owners
		}

	}
}

// StreamListener exposes a pollable socket for descriptor handoff.
type StreamListener interface {
	net.Listener
	syscall.Conn
}

type managedListener struct {
	StreamListener
	unregister func()
	closed     chan struct{}
	closeOnce  sync.Once
}

// Close unregisters the listener and wakes any pending Accept call.
func (l *managedListener) Close() error {
	l.closeOnce.Do(func() { close(l.closed); l.unregister() })
	return l.StreamListener.Close()
}

// Accept waits for activation before accepting a client from the shared socket.
func (l *managedListener) Accept() (net.Conn, error) {
	if err := waitActive(l.closed); err != nil {
		return nil, err
	}
	return l.StreamListener.Accept()
}

// ListenStream creates or adopts a stream listener and gates Accept until
// activation. Open receives nil on first bind and takes ownership of a
// non-nil file on success. The key must be unique and comma-free.
func ListenStream(key string, open func(*os.File) (StreamListener, error)) (net.Listener, error) {
	if key == "" || strings.Contains(key, ",") {
		return nil, fmt.Errorf("invalid stream key")
	}
	f := takeInherited(key)
	ln, err := open(f)
	if err != nil {
		if f != nil {
			_ = f.Close()
		}
		return nil, err
	}
	return wrapStream(key, ln), nil
}

func wrapStream(key string, ln StreamListener) net.Listener {
	return &managedListener{StreamListener: ln, unregister: registerSocket(key, ln), closed: make(chan struct{})}
}

func wrapUDP(key string, conn *net.UDPConn) *UDPConn {
	return &UDPConn{UDPConn: conn, unregister: registerSocket(key, conn), closed: make(chan struct{})}
}

func listenTCP(addr string) (net.Listener, error) {
	key := tcpKey(addr)
	var l net.Listener
	var err error
	if f := takeInherited(key); f != nil {
		l, err = net.FileListener(f)
		_ = f.Close() // FileListener duplicates the inherited descriptor.
	} else {
		l, err = net.Listen(networkFor("tcp", addr), addr)
	}
	if err != nil {
		return nil, err
	}
	tcp, ok := l.(*net.TCPListener)
	if !ok {
		_ = l.Close()
		return nil, fmt.Errorf("inherited %s is not a TCP listener", key)
	}
	return wrapStream(key, tcp), nil
}

func listenUDP(addr string) (*UDPConn, error) {
	key := udpKey(addr)
	var conn *net.UDPConn
	if f := takeInherited(key); f != nil {
		pc, err := net.FilePacketConn(f)
		_ = f.Close()
		if err != nil {
			return nil, err
		}
		var ok bool
		conn, ok = pc.(*net.UDPConn)
		if !ok {
			_ = pc.Close()
			return nil, fmt.Errorf("inherited %s is not a UDP socket", key)
		}
	} else {
		udpAddr, err := net.ResolveUDPAddr("udp", addr)
		if err != nil {
			return nil, err
		}
		conn, err = net.ListenUDP(networkFor("udp", addr), udpAddr)
		if err != nil {
			return nil, err
		}
	}
	return wrapUDP(key, conn), nil
}

// duplicateSockets holds the registry lock until every live socket has been
// duplicated. Close cannot unregister midway through the handoff snapshot.
func duplicateSockets() (keys []string, files []*os.File, err error) {
	mu.Lock()
	defer mu.Unlock()
	for _, key := range order {
		owners := registered[key]
		for _, owner := range owners[1:] {
			if socketAddress(owner) != socketAddress(owners[0]) {
				closeFiles(files)
				return nil, nil, fmt.Errorf("multiple bound addresses share upgrade key %s", key)
			}
		}
		f, e := DuplicateSocket(owners[len(owners)-1])
		if e != nil {
			closeFiles(files)
			return nil, nil, fmt.Errorf("duplicate %s: %w", key, e)
		}
		keys = append(keys, key)
		files = append(files, f)
	}
	return
}

func closeFiles(files []*os.File) {
	for _, f := range files {
		_ = f.Close()
	}
}

func cloneTCP(addr string, source net.Listener) (net.Listener, error) {
	owner, ok := source.(socketFile)
	if !ok {
		return nil, fmt.Errorf("TCP listener cannot be duplicated")
	}
	f, err := DuplicateSocket(owner)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	l, err := net.FileListener(f)
	if err != nil {
		return nil, err
	}
	tcp, ok := l.(*net.TCPListener)
	if !ok {
		_ = l.Close()
		return nil, fmt.Errorf("duplicated socket is not TCP")
	}
	return wrapStream(tcpKey(addr), tcp), nil
}

func cloneUDP(addr string, source *UDPConn) (*UDPConn, error) {
	f, err := DuplicateSocket(source)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	pc, err := net.FilePacketConn(f)
	if err != nil {
		return nil, err
	}
	udp, ok := pc.(*net.UDPConn)
	if !ok {
		_ = pc.Close()
		return nil, fmt.Errorf("duplicated socket is not UDP")
	}
	return wrapUDP(udpKey(addr), udp), nil
}

func socketAddress(socket socketFile) string {
	if l, ok := socket.(interface{ Addr() net.Addr }); ok {
		return l.Addr().String()
	}
	return socket.(interface{ LocalAddr() net.Addr }).LocalAddr().String()
}
