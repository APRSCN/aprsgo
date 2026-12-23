//go:build linux

package sctpstream

import (
	"io"
	"os"
	"sync"

	"github.com/ishidawataru/sctp"
	"golang.org/x/sys/unix"
)

// Bound whole SCTP messages separately from individual line and frame sizes
const maxRecordBytes = 16 * 1024

type recordBuffer struct {
	mu         sync.Mutex
	data       [maxRecordBytes]byte
	start, end int
	discarding bool
}

// Read exposes fully framed messages through net.Conn. The caller may make
// short reads without affecting the SCTP record boundary or the next record
func (c *sctpConn) Read(dst []byte) (int, error) {
	if len(dst) == 0 {
		return 0, nil
	}
	b := &c.record
	b.mu.Lock()
	defer b.mu.Unlock()
	for b.start == b.end {
		n, flags, err := c.recv(b.data[:])
		if err != nil {
			return 0, err
		}
		if n == 0 {
			return 0, io.EOF
		}
		if flags&sctp.MSG_NOTIFICATION != 0 {
			continue
		}
		// Never interpret a tail of an oversized message as a fresh packet
		more := flags&unix.MSG_EOR == 0
		if b.discarding || more || flags&unix.MSG_TRUNC != 0 {
			b.discarding = more
			continue
		}
		b.start = 0
		b.end, err = completeRecord(b.data[:n])
		if err != nil {
			return 0, err
		}
	}
	n := copy(dst, b.data[b.start:b.end])
	b.start += n
	return n, nil
}

func (c *sctpConn) recv(buf []byte) (n, flags int, err error) {
	raw, err := c.file.SyscallConn()
	if err != nil {
		return 0, 0, err
	}
	var recvErr error
	err = raw.Read(func(fd uintptr) bool {
		for {
			n, _, flags, _, recvErr = unix.Recvmsg(int(fd), buf, nil, 0)
			if recvErr != unix.EINTR {
				return recvErr != unix.EAGAIN && recvErr != unix.EWOULDBLOCK
			}
		}
	})
	if err == nil && recvErr != nil {
		err = os.NewSyscallError("recvmsg", recvErr)
	}
	return n, flags, err
}
