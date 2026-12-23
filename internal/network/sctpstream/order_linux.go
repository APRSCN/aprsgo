//go:build linux

package sctpstream

import (
	"errors"
	"net"
	"time"

	"github.com/APRSCN/aprsgo/internal/infra/logger"
	"go.uber.org/zap"

	"github.com/ishidawataru/sctp"
)

// WriteLogin sends the ordered login reply and publishes its completion
// as one operation. A peer can receive and acknowledge the reply before
// the goroutine that called Write is scheduled again
func (c *sctpConn) WriteLogin(b []byte) (int, error) {
	c.handshake.Lock()
	defer c.handshake.Unlock()
	n, err := c.Write(b)
	if err == nil && n == len(b) {
		c.loginWritten = time.Now()
	}
	return n, err
}

// ReadyForData waits for the peer's cumulative acknowledgement. Until then
// unordered data could overtake a retransmission of the login reply.
func (c *sctpConn) ReadyForData() (bool, error) {
	if c.ready.Load() {
		return true, nil
	}
	c.handshake.Lock()
	defer c.handshake.Unlock()
	if c.ready.Load() {
		return true, nil
	}
	if c.loginWritten.IsZero() {
		return false, nil
	}
	err := c.control(func(socket *sctp.SCTPConn) error {
		status, err := socket.GetStatus()
		if err != nil {
			return err
		}
		if status.Unackdata != 0 {
			if time.Since(c.loginWritten) < 10*time.Second {
				return nil
			}
			logger.L.Warn("Timed out waiting for SCTP login acknowledgement", zap.String("peer", c.remote.String()))
		}
		if err := enableUnordered(socket); err != nil {
			return err
		}
		c.ready.Store(true)
		return nil
	})
	return c.ready.Load(), err
}

// Some upstreams wait for a login acknowledgement before forwarding.
// RFC 6458 section 8.1.19 allows an immediate SACK for the handshake,
// even if the new uplink is otherwise silent
func (c *sctpConn) acknowledgeLogin() error {
	return c.control(func(socket *sctp.SCTPConn) error {
		initial, err := socket.GetSackTimer()
		if err != nil || initial.SackFrequency == 1 {
			return err
		}
		if err := socket.SetSackTimer(&sctp.SackTimer{SackFrequency: 1}); err != nil {
			return err
		}
		c.dataSACK = initial
		return nil
	})
}

// Unordered switches an uplink to unordered delivery after the remote login
// response has confirmed the ordered login request.
func Unordered(conn net.Conn) error {
	c, ok := conn.(*sctpConn)
	if !ok {
		return errors.New("expected an SCTP connection")
	}
	return c.control(func(socket *sctp.SCTPConn) error {
		// A transferred data socket already has the original settings
		if c.dataSACK != nil {
			if err := socket.SetSackTimer(c.dataSACK); err != nil {
				return err
			}
		}
		return enableUnordered(socket)
	})
}

func enableUnordered(socket *sctp.SCTPConn) error {
	info, err := socket.GetDefaultSentParam()
	if err != nil {
		return err
	}
	info.Flags |= sctp.SCTP_UNORDERED
	return socket.SetDefaultSentParam(info)
}

// The library view borrows the descriptor only while Control holds it open.
func (c *sctpConn) control(f func(*sctp.SCTPConn) error) error {
	raw, err := c.file.SyscallConn()
	if err != nil {
		return err
	}
	var result error
	err = raw.Control(func(fd uintptr) { result = f(sctp.NewSCTPConn(int(fd), nil)) })
	if err != nil {
		return err
	}
	return result
}
