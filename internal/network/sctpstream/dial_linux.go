//go:build linux

// Package sctpstream provides cancellable one-to-one SCTP streams on Linux.
package sctpstream

import (
	"context"
	"errors"
	"net"
	"os"
	"strconv"
	"time"

	"github.com/ishidawataru/sctp"
	"golang.org/x/sys/unix"
)

// Dial tries the resolved remote addresses and binds both configured local
// addresses to the same association when available.
func Dial(ctx context.Context, addr, v4, v6 string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	n, err := strconv.ParseUint(port, 10, 16)
	if err != nil {
		return nil, err
	}
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	if len(ips) == 0 {
		return nil, &net.AddrError{Err: "no remote address", Addr: host}
	}
	var local sctp.SCTPAddr
	for _, h := range []string{v4, v6} {
		if h == "" {
			continue
		}
		ip := net.ParseIP(h)
		if ip == nil {
			return nil, &net.AddrError{Err: "invalid local address", Addr: h}
		}
		local.IPAddrs = append(local.IPAddrs, net.IPAddr{IP: ip})
	}
	for i, ip := range ips {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		attempt, cancel := context.WithCancel(ctx)
		if deadline, ok := ctx.Deadline(); ok {
			cancel()
			attempt, cancel = context.WithTimeout(ctx, time.Until(deadline)/time.Duration(len(ips)-i))
		}
		var conn net.Conn
		conn, err = dialOne(attempt, &local, ip, int(n), v6 != "")
		cancel()
		if err == nil {
			return conn, nil
		}
	}
	return nil, &net.OpError{Op: "dial", Net: "sctp", Addr: &sctp.SCTPAddr{IPAddrs: ips, Port: int(n)}, Err: err}
}

func dialOne(ctx context.Context, local *sctp.SCTPAddr, ip net.IPAddr, port int, dual bool) (net.Conn, error) {
	family := unix.AF_INET
	var address unix.Sockaddr
	if dual || ip.IP.To4() == nil {
		family = unix.AF_INET6
		sa := &unix.SockaddrInet6{Port: port}
		copy(sa.Addr[:], ip.IP.To16())
		if ip.Zone != "" {
			iface, err := net.InterfaceByName(ip.Zone)
			if err != nil {
				return nil, err
			}
			sa.ZoneId = uint32(iface.Index)
		}
		address = sa
	} else {
		sa := &unix.SockaddrInet4{Port: port}
		copy(sa.Addr[:], ip.IP.To4())
		address = sa
	}
	fd, err := unix.Socket(family, unix.SOCK_STREAM|unix.SOCK_NONBLOCK|unix.SOCK_CLOEXEC, unix.IPPROTO_SCTP)
	if err != nil {
		return nil, os.NewSyscallError("socket", err)
	}
	file := os.NewFile(uintptr(fd), "sctp-uplink")
	owned := true
	defer func() {
		if owned {
			_ = file.Close()
		}
	}()
	if family == unix.AF_INET6 {
		if err := unix.SetsockoptInt(fd, unix.IPPROTO_IPV6, unix.IPV6_V6ONLY, 0); err != nil {
			return nil, err
		}
	}
	_ = unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_SNDBUF, 256*1024)
	_ = unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_RCVBUF, 256*1024)
	if err := unix.SetsockoptInt(fd, unix.IPPROTO_SCTP, sctp.SCTP_NODELAY, 1); err != nil {
		return nil, err
	}
	if len(local.IPAddrs) > 0 {
		if err := sctp.SCTPBind(fd, local, sctp.SCTP_BINDX_ADD_ADDR); err != nil {
			return nil, err
		}
	}
	if err := unix.Connect(fd, address); err != nil {
		if !errors.Is(err, unix.EINPROGRESS) && !errors.Is(err, unix.EINTR) {
			return nil, err
		}
		if err := waitConnected(ctx, file); err != nil {
			return nil, err
		}
	}
	if err := file.SetDeadline(time.Time{}); err != nil {
		return nil, err
	}
	src, err := unix.Getsockname(fd)
	if err != nil {
		return nil, err
	}
	dst, err := unix.Getpeername(fd)
	if err != nil {
		return nil, err
	}
	conn := &sctpConn{file: file, local: sctpSocketAddr(src), remote: sctpSocketAddr(dst)}
	if err := conn.acknowledgeLogin(); err != nil {
		return nil, err
	}
	owned = false
	return conn, nil
}

func waitConnected(ctx context.Context, file *os.File) error {
	raw, err := file.SyscallConn()
	if err != nil {
		return err
	}
	done := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(done)
		_ = file.SetWriteDeadline(time.Now())
	})
	var result error
	err = raw.Write(func(fd uintptr) bool {
		// Check before sleeping. A fast handshake may already have produced
		// the only writable edge before the poller was prepared for this call
		code, getErr := unix.GetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_ERROR)
		if getErr != nil {
			result = os.NewSyscallError("getsockopt", getErr)
			return true
		}
		switch errno := unix.Errno(code); errno {
		case unix.EINPROGRESS, unix.EALREADY, unix.EINTR:
			return false
		case unix.EISCONN:
			return true
		case 0:
			// An empty error queue alone does not mean the peer is ready
			_, peerErr := unix.Getpeername(int(fd))
			if errors.Is(peerErr, unix.ENOTCONN) {
				return false
			}
			result = os.NewSyscallError("getpeername", peerErr)
		default:
			result = os.NewSyscallError("connect", errno)
		}
		return true
	})
	if !stop() {
		<-done
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return err
	}
	return result
}
