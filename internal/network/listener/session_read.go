package listener

import (
	"errors"
	"io"
	"net"
	"strings"
	"time"

	"github.com/APRSCN/aprsgo/internal/infra/logger"
	"github.com/APRSCN/aprsgo/internal/is2"
	"github.com/APRSCN/aprsgo/internal/metrics"
	"github.com/APRSCN/aprsutils/wire"
	"go.uber.org/zap"
)

func (c *clientSession) readLoop(conn net.Conn) {
	c.readFrom(conn, nil)
}

func (c *clientSession) readFrom(conn net.Conn, prefix []byte) {
	loginDeadline := c.uptime.Add(loginTimeoutDur())
	clientTimeout := clientTimeoutDur()
	lineCount := 0
	reader := wire.NewReader(conn, c.inputBuffer)
	if len(prefix) > 0 {
		reader.Resume(prefix)
	}
	for {
		lineCount++

		// Prelogin comments must not extend the connection's login deadline
		readDeadline := c.lastActiveTime().Add(clientTimeout)
		if !c.loggedIn {
			readDeadline = loginDeadline
		}
		if err := conn.SetReadDeadline(readDeadline); err != nil {
			return
		}

		if c.pauseInput(reader, nil) {
			continue
		}

		// Disconnect clients that never log in
		if !c.loggedIn && !time.Now().Before(loginDeadline) {
			return
		}

		if c.binary.Load() {
			if !c.readIS2(reader) {
				return
			}
			continue
		}
		if !c.readText(conn, reader, lineCount == 1) {
			return
		}
	}
}

// readText consumes one command or packet and reports whether to keep reading
func (c *clientSession) readText(conn net.Conn, reader *wire.Reader, first bool) bool {
	before := reader.BytesRead()
	var line string
	var err error
	if c.loggedIn && c.quirks {
		line, err = reader.ReadPaddedLine(wire.MaxCommandLength)
	} else {
		line, err = reader.ReadLine(wire.MaxCommandLength)
	}
	c.updateCounters(func(s *metrics.Counters) { s.AddReceivedBytes(reader.BytesRead() - before) })
	if err != nil {
		var netErr net.Error
		switch {
		case errors.Is(err, wire.ErrInvalidLine):
			c.metadata = nil
			c.updateCounters(func(s *metrics.Counters) { s.AddReceivedErrors(1) })
			return true
		case errors.As(err, &netErr) && netErr.Timeout():
			return c.pauseInput(reader, nil)
		case !errors.Is(err, io.EOF):
			logger.L.Debug("Client read failed", zap.Stringer("remote", conn.RemoteAddr()), zap.Error(err))
		}
		return false
	}

	if !c.loggedIn && first && isNonAPRSProbe(line) {
		logger.L.Debug("Rejecting non-APRS probe connection", zap.Stringer("remote", conn.RemoteAddr()))
		return false
	}
	if !strings.HasPrefix(line, "#") && !isLoginCommand(line) {
		if err := wire.ValidatePacket(line); err != nil {
			if c.directiveMode && c.loggedIn {
				c.metadata = nil
				c.updateCounters(func(s *metrics.Counters) { s.AddReceivedErrors(1) })
				return true
			}
			return false
		}
		if c.quirks && c.loggedIn {
			line = normaliseHeader(line)
		}
	}
	if line == "" {
		return true
	}
	c.mu.Lock()
	c.lastActive = time.Now()
	c.mu.Unlock()

	if !c.loggedIn && c.listenerConfig != nil && c.listenerConfig.upgrade && is2.Upgrade(line) {
		if err := c.startIS2(true); err != nil {
			return false
		}
		before := reader.BytesRead()
		err := reader.SwitchToBinary(is2.STX, wire.MaxCommandLength*2, func() { logger.L.Debug("IS2 upgrade: discarding a plaintext line") })
		c.updateCounters(func(s *metrics.Counters) { s.AddReceivedBytes(reader.BytesRead() - before) })
		return err == nil
	}
	c.server.processPacket(c, line)
	return !c.closed.Load()
}

// normaliseHeader removes only trailing padding from station names and hops.
func normaliseHeader(line string) string {
	header, body, ok := strings.Cut(line, ":")
	if !ok || !strings.Contains(header, " ") {
		return line
	}
	src, path, ok := strings.Cut(header, ">")
	if !ok {
		return line
	}
	hops := strings.Split(path, ",")
	for i := range hops {
		hops[i] = strings.TrimRight(hops[i], " ")
	}
	return strings.TrimRight(src, " ") + ">" + strings.Join(hops, ",") + ":" + body
}
