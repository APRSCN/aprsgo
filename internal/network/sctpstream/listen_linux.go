//go:build linux

package sctpstream

import (
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/ishidawataru/sctp"
	"golang.org/x/sys/unix"
)

// The SCTP library's connections do not implement deadlines. Nonblocking
// one-to-one sockets use Go's file poller for cancellable accept/read/write.
type sctpListener struct {
	file *os.File
	raw  syscall.RawConn
	addr net.Addr
}

type sctpConn struct {
	record        recordBuffer
	handshake     sync.Mutex
	loginWritten  time.Time
	dataSACK      *sctp.SackTimer
	ready         atomic.Bool
	file          *os.File
	local, remote net.Addr
}

// Bind one or several local addresses to an SCTP endpoint
func listen(addr string) (*sctpListener, error) {
	a, err := localAddrs(addr)
	if err != nil {
		return nil, err
	}
	family := unix.AF_INET
	if len(a.IPAddrs) == 0 {
		a.IPAddrs = []net.IPAddr{{IP: net.IPv6zero}}
	}
	for _, ip := range a.IPAddrs {
		if ip.IP.To4() == nil {
			family = unix.AF_INET6
		}
	}
	fd, err := unix.Socket(family, unix.SOCK_STREAM|unix.SOCK_NONBLOCK|unix.SOCK_CLOEXEC, unix.IPPROTO_SCTP)
	if err != nil {
		return nil, os.NewSyscallError("socket", err)
	}
	file := os.NewFile(uintptr(fd), "sctp-listener")
	ok := false
	defer func() {
		if !ok {
			_ = file.Close()
		}
	}()
	if family == unix.AF_INET6 {
		if err := unix.SetsockoptInt(fd, unix.IPPROTO_IPV6, unix.IPV6_V6ONLY, 0); err != nil {
			return nil, err
		}
	}
	if err := unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_REUSEADDR, 1); err != nil {
		return nil, err
	}
	_ = unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_SNDBUF, 256*1024)
	_ = unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_RCVBUF, 256*1024)
	if err := unix.SetsockoptInt(fd, unix.IPPROTO_SCTP, sctp.SCTP_NODELAY, 1); err != nil {
		return nil, err
	}
	if err := sctp.SCTPBind(fd, a, sctp.SCTP_BINDX_ADD_ADDR); err != nil {
		return nil, err
	}
	if err := unix.Listen(fd, unix.SOMAXCONN); err != nil {
		return nil, err
	}
	sa, err := unix.Getsockname(fd)
	if err != nil {
		return nil, err
	}
	raw, err := file.SyscallConn()
	if err != nil {
		return nil, err
	}
	// Fail at bind time if this platform cannot register the socket for polling
	if err := file.SetDeadline(time.Time{}); err != nil {
		return nil, err
	}
	ok = true
	return &sctpListener{file: file, raw: raw, addr: sctpSocketAddr(sa)}, nil
}

func localAddrs(addr string) (*sctp.SCTPAddr, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	if !strings.Contains(host, ",") {
		return sctp.ResolveSCTPAddr("sctp", addr)
	}
	n, err := strconv.ParseUint(port, 10, 16)
	if err != nil {
		return nil, err
	}
	a := &sctp.SCTPAddr{Port: int(n)}
	for _, h := range strings.Split(host, ",") {
		ip := net.ParseIP(h)
		if ip == nil || ip.IsUnspecified() {
			return nil, &net.AddrError{Err: "invalid SCTP bind address", Addr: h}
		}
		a.IPAddrs = append(a.IPAddrs, net.IPAddr{IP: ip})
	}
	return a, nil
}

// Accept waits for a new non-blocking SCTP association.
func (l *sctpListener) Accept() (net.Conn, error) {
	var fd int
	var remote unix.Sockaddr
	var acceptErr error
	err := l.raw.Read(func(listenerFD uintptr) bool {
		for {
			fd, remote, acceptErr = unix.Accept4(int(listenerFD), unix.SOCK_NONBLOCK|unix.SOCK_CLOEXEC)
			if acceptErr != unix.EINTR {
				return acceptErr != unix.EAGAIN && acceptErr != unix.EWOULDBLOCK
			}
		}
	})
	if err == nil {
		err = acceptErr
	}
	if err != nil {
		return nil, &net.OpError{Op: "accept", Net: "sctp", Addr: l.addr, Err: err}
	}
	file := os.NewFile(uintptr(fd), "sctp-connection")
	local, err := unix.Getsockname(fd)
	if err == nil {
		err = file.SetDeadline(time.Time{})
	}
	if err != nil {
		_ = file.Close()
		return nil, err
	}
	return &sctpConn{file: file, local: sctpSocketAddr(local), remote: sctpSocketAddr(remote)}, nil
}

// Close releases the socket and interrupts pending I/O.
func (l *sctpListener) Close() error { return l.file.Close() }

// Addr returns the bound SCTP addresses and port.
func (l *sctpListener) Addr() net.Addr { return l.addr }

// Write submits bytes to the SCTP socket, subject to its write deadline.
func (c *sctpConn) Write(b []byte) (int, error) { return c.file.Write(b) }

// Close releases the socket and interrupts pending I/O.
func (c *sctpConn) Close() error { return c.file.Close() }

// LocalAddr returns the local endpoint of the association.
func (c *sctpConn) LocalAddr() net.Addr { return c.local }

// RemoteAddr returns the peer endpoint of the association.
func (c *sctpConn) RemoteAddr() net.Addr { return c.remote }

// SetDeadline sets both I/O deadlines. A zero time clears them.
func (c *sctpConn) SetDeadline(t time.Time) error { return c.file.SetDeadline(t) }

// SetReadDeadline sets the deadline for pending and future reads.
func (c *sctpConn) SetReadDeadline(t time.Time) error { return c.file.SetReadDeadline(t) }

// SetWriteDeadline sets the deadline for pending and future writes.
func (c *sctpConn) SetWriteDeadline(t time.Time) error { return c.file.SetWriteDeadline(t) }

func sctpSocketAddr(sa unix.Sockaddr) net.Addr {
	a := &sctp.SCTPAddr{}
	switch sa := sa.(type) {
	case *unix.SockaddrInet4:
		a.Port = sa.Port
		a.IPAddrs = []net.IPAddr{{IP: net.IP(sa.Addr[:])}}
	case *unix.SockaddrInet6:
		a.Port = sa.Port
		ip := net.IPAddr{IP: net.IP(sa.Addr[:])}
		if sa.ZoneId != 0 {
			ip.Zone = strconv.FormatUint(uint64(sa.ZoneId), 10)
		}
		a.IPAddrs = []net.IPAddr{ip}
	}
	return a
}
