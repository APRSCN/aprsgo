// Package upgrade passes listening sockets to a replacement process on Unix.
// The in-place path can also carry established TCP and SCTP sessions.
package upgrade

import (
	"context"
	"net"
	"sync"
	"time"
)

// envFDList is the environment variable carrying the inherited-socket map from
// parent to child: a comma-separated list of "key" entries, in the same order
// as the extra file descriptors (which start at fd 3 in the child).
const envFDList = "APRSGO_UPGRADE_FDS"

// Explicit IPv4 wildcards must not also accept IPv6 through Go's automatic
// dual-stack binding. An IPv6 wildcard retains dual-stack behaviour.
func networkFor(proto, addr string) string {
	host, _, err := net.SplitHostPort(addr)
	if err == nil && net.ParseIP(host).To4() != nil {
		return proto + "4"
	}
	return proto
}

func tcpKey(addr string) string { return "tcp:" + addr }
func udpKey(addr string) string { return "udp:" + addr }

// ListenTCP returns a TCP listener for addr, adopting an inherited socket if
// one was passed by a parent process during an upgrade, otherwise binding
// fresh. The returned listener is registered for a future handoff.
func ListenTCP(addr string) (net.Listener, error) {
	return listenTCP(addr)
}

// ListenUDP returns a UDP packet connection for addr, adopting an inherited
// socket if available, otherwise binding fresh, and registers it for handoff.
func ListenUDP(addr string) (*UDPConn, error) {
	return listenUDP(addr)
}

// Supported reports whether socket handoff is available on this platform.
func Supported() bool { return supported() }

// Perform waits for the replacement's local services to be ready and activated.
// On failure it terminates the child; the caller keeps serving. Established
// sessions are not transferred, and upstream connectivity is not a readiness gate.
func Perform() (pid int, err error) { return PerformContext(context.Background()) }

// PerformContext starts a replacement with a 30-second ceiling. Cancellation
// before activation aborts the handoff.
func PerformContext(ctx context.Context) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return perform(ctx)
}

// PrepareChild reads the inherited resources before any services start.
func PrepareChild() error { return prepareChild() }

// NotifyReady activates a replacement only after its parent authorises handoff.
// Call after local services are initialised; transport workers wait for activation.
func NotifyReady(ctx context.Context) error { return notifyReady(ctx) }

// CleanupChild releases startup IPC and any inherited sockets not adopted.
func CleanupChild() { cleanupChild() }

// WaitActive prevents replacement workers from opening outgoing links early.
func WaitActive(ctx context.Context) error { return waitActive(ctx.Done()) }

// CloneTCP reserves a duplicate of an active TCP listener for transactional reload.
func CloneTCP(addr string, source net.Listener) (net.Listener, error) { return cloneTCP(addr, source) }

// CloneUDP reserves a duplicate of an active UDP socket for transactional
// reload.
func CloneUDP(addr string, source *UDPConn) (*UDPConn, error) { return cloneUDP(addr, source) }

// UDPConn unregisters its socket when closed, including during reload rollback.
type UDPConn struct {
	*net.UDPConn
	unregister func()
	closed     chan struct{}
	closeOnce  sync.Once
}

// Close unregisters the socket and interrupts pending reads.
func (c *UDPConn) Close() error {
	c.closeOnce.Do(func() {
		if c.closed != nil {
			close(c.closed)
		}
		if c.unregister != nil {
			c.unregister()
		}
	})
	return c.UDPConn.Close()
}

// ReadFromUDP waits for activation before reading a datagram and its source.
func (c *UDPConn) ReadFromUDP(buf []byte) (int, *net.UDPAddr, error) {
	if err := waitActive(c.closed); err != nil {
		return 0, nil, err
	}
	return c.UDPConn.ReadFromUDP(buf)
}
