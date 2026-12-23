//go:build linux

package sctpstream

import (
	"bytes"
	"errors"
	"net"
	"net/url"
	"os"
	"syscall"
	"time"

	"github.com/APRSCN/aprsgo/internal/upgrade"
	"golang.org/x/sys/unix"
)

// Listen opens or adopts one SCTP endpoint. The upgrade environment separates
// sockets with commas, so multihomed addresses need escaping.
func Listen(addr string) (net.Listener, error) {
	return upgrade.ListenStream("sctp:"+url.PathEscape(addr), func(f *os.File) (upgrade.StreamListener, error) {
		if f == nil {
			return listen(addr)
		}
		local, err := inheritedAddress(f, true)
		if err != nil {
			return nil, err
		}
		raw, err := f.SyscallConn()
		if err != nil {
			return nil, err
		}
		return &sctpListener{file: f, addr: local, raw: raw}, nil
	})
}

// SyscallConn exposes the pollable socket for descriptor handoff.
func (l *sctpListener) SyscallConn() (syscall.RawConn, error) { return l.file.SyscallConn() }

// SyscallConn exposes the pollable socket for descriptor handoff.
func (c *sctpConn) SyscallConn() (syscall.RawConn, error) { return c.file.SyscallConn() }

// Snapshot records only data already removed from the kernel. The caller
// must first park both the reader and the delivery worker.
func (c *sctpConn) Snapshot() State {
	r := &c.record
	r.mu.Lock()
	defer r.mu.Unlock()
	return State{Unread: bytes.Clone(r.data[r.start:r.end]), Discarding: r.discarding, Unordered: c.ready.Load()}
}

func inheritedAddress(f *os.File, listener bool) (net.Addr, error) {
	fd := int(f.Fd())
	protocol, err := unix.GetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_PROTOCOL)
	if err != nil {
		return nil, err
	}
	accepting, err := unix.GetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_ACCEPTCONN)
	if err != nil {
		return nil, err
	}
	if protocol != unix.IPPROTO_SCTP || (accepting != 0) != listener {
		return nil, errors.New("unexpected inherited SCTP socket")
	}
	local, err := unix.Getsockname(fd)
	if err != nil {
		return nil, err
	}
	if err = f.SetDeadline(time.Time{}); err != nil {
		return nil, err
	}
	return sctpSocketAddr(local), nil
}

// FileConn restores a live association from a duplicate of f, leaving f owned
// by the caller. The kernel retains the ordered or unordered send parameters.
func FileConn(f *os.File, saved State) (net.Conn, error) {
	if len(saved.Unread) > maxRecordBytes || len(saved.Unread) > 0 && saved.Discarding {
		return nil, errors.New("invalid saved SCTP record")
	}
	file, err := upgrade.DuplicateSocket(f)
	if err != nil {
		return nil, err
	}
	local, err := inheritedAddress(file, false)
	if err != nil {
		_ = file.Close()
		return nil, err
	}
	remote, err := unix.Getpeername(int(file.Fd()))
	if err != nil {
		_ = file.Close()
		return nil, err
	}
	c := &sctpConn{file: file, local: local, remote: sctpSocketAddr(remote)}
	c.record.end = copy(c.record.data[:], saved.Unread)
	c.record.discarding = saved.Discarding
	c.ready.Store(saved.Unordered)
	c.loginWritten = time.Now()
	return c, nil
}
