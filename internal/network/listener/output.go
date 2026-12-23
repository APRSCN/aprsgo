package listener

import (
	"errors"
	"io"
	"net"
	"net/netip"
	"time"

	pb "github.com/APRSCN/aprsgo/internal/is2/aprsis2"
	"github.com/APRSCN/aprsgo/internal/metrics"
)

// ErrOutputOverflow terminates a session whose output exceeds its byte or slot budget.
var ErrOutputOverflow = errors.New("output queue full")

type outputLine struct {
	pause      *sessionPause
	wire       []byte
	message    bool
	login      bool
	closeAfter bool
	frames     bool
	packets    uint64
}

func (line outputLine) business() bool { return line.count() > 0 }
func (line outputLine) count() uint64 {
	if line.frames || line.packets > 0 {
		return line.packets
	}
	if len(line.wire) > 0 && line.wire[0] != '#' {
		return 1
	}
	return 0
}

// reject writes the last protocol response in order before closing the socket.
// It runs on the reader with no session or registry locks held.
func (c *clientSession) reject(reason string) {
	c.noteClose(reason)
	if err := c.enqueue(outputLine{wire: []byte("# " + reason + "\r\n"), closeAfter: true}); err != nil {
		c.Close()
		return
	}
	c.awaitClosure()
}

func (c *clientSession) awaitClosure() {
	select {
	case <-c.outputStop:
	case <-time.After(time.Second):
		c.Close()
	}
}

// Send admits a line to the bounded queue. Overflow ends the session, including
// calls from protocol handlers that already hold c.mu.
func (c *clientSession) Send(data string) error {
	c.sendMu.Lock()
	defer c.sendMu.Unlock()
	if c.binary.Load() {
		if len(data) == 0 || data[0] == '#' {
			return nil
		}
		return c.frameLocked(&pb.IS2Message{Type: pb.IS2Message_IS_PACKET, IsPacket: []*pb.ISPacket{{Type: pb.ISPacket_IS_PACKET, IsPacketData: []byte(data)}}})
	}
	return c.enqueueLocked(outputLine{wire: []byte(data + "\r\n")})
}

func (c *clientSession) enqueue(line outputLine) error {
	c.sendMu.Lock()
	defer c.sendMu.Unlock()
	return c.enqueueLocked(line)
}

func (c *clientSession) enqueueLocked(line outputLine) error {
	if c.closed.Load() {
		return net.ErrClosed
	}
	n := int64(len(line.wire))
	if c.outputBudget == 0 || c.outQBytes.Load()+n <= c.outputBudget {
		c.outQBytes.Add(n)
		select {
		case c.sendCh <- &line:
			return nil
		default:
			c.outQBytes.Add(-n)
		}
	}
	c.updateCounters(func(s *metrics.Counters) { s.AddQueueOverflows(1) })
	c.discardOutput(line)
	c.noteClose(ErrOutputOverflow.Error())
	c.stopOutputLocked()
	return ErrOutputOverflow
}

func (c *clientSession) stopOutputLocked() {
	if c.closed.Swap(true) {
		return
	}
	if c.outputStop != nil {
		close(c.outputStop)
	}
	if c.sendCh != nil {
		close(c.sendCh)
	}
}

func (c *clientSession) updateCounters(update func(*metrics.Counters)) {
	if c.stats != nil {
		update(c.stats)
	}
	if c.server != nil && c.server.stats != nil {
		update(c.server.stats)
	}
	update(&globalStats)
}

func (c *clientSession) discardOutput(line outputLine) {
	if line.business() {
		c.updateCounters(func(s *metrics.Counters) { s.AddDroppedPackets(line.count()) })
	}
}

func (c *clientSession) startWriter() {
	c.sendMu.Lock()
	if c.closed.Load() {
		c.sendMu.Unlock()
		return
	}
	// Reserve pointer slots only after connection admission. The separate
	// byte budget also bounds bursts of large packets or binary frames
	if c.sendCh == nil {
		slots := outQCap
		if c.outputBudget > 0 {
			slots = int(min(8192, max(16, c.outputBudget/64)))
		}
		c.sendCh = make(chan *outputLine, slots)
	}
	c.outputStop = make(chan struct{})
	stop := c.outputStop
	c.sendMu.Unlock()
	// This owner interrupts a blocked socket write when admission fails. The
	// producer only signals it and never waits for c.mu or network I/O.
	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		<-stop
		c.Close()
	}()
	c.wg.Go(c.runWriter)
}

func (c *clientSession) runWriter() {
	var held *outputLine
	var scratch []byte
	defer func() {
		if held != nil {
			c.releaseUnsent(held)
		}
		for line := range c.sendCh {
			c.releaseUnsent(line)
		}
	}()
	sctp := c.listenerConfig != nil && c.listenerConfig.Protocol == "sctp"
	for {
		line := held
		held = nil
		if line == nil {
			line = <-c.sendCh
		}
		if line == nil {
			return
		}
		if c.closed.Load() {
			c.releaseUnsent(line)
			return
		}
		if line.pause != nil {
			close(line.pause.drained)
			<-line.pause.resume
			continue
		}
		var messages int64
		if line.message {
			messages = 1
		}
		c.mu.Lock()
		target := outputTarget{c.conn, c.udpFeed, c.udpDestination}
		c.mu.Unlock()
		if target.udp == nil && line.business() && (sctp || len(c.sendCh) > 0) {
			held, messages = c.packStream(line, messages, sctp, &scratch)
		}
		err := c.writeLine(*line, target)
		c.outQBytes.Add(-int64(len(line.wire)))
		if err != nil {
			c.noteClose(err.Error())
			c.updateCounters(func(s *metrics.Counters) { s.AddSendErrors(1) })
			c.discardOutput(*line)
			c.Close()
			return
		}
		if line.closeAfter {
			c.Close()
			return
		}
		if messages > 0 {
			c.msgRcpts.Add(messages)
		}
	}
}

func (c *clientSession) releaseUnsent(line *outputLine) {
	c.outQBytes.Add(-int64(len(line.wire)))
	c.discardOutput(*line)
}

// Pack only complete, adjacent business writes. A control line, upgrade
// barrier or payload that does not fit remains first in the next round.
// Both the held line and the in-flight message retain their byte reservations.
func (c *clientSession) packStream(line *outputLine, messages int64, sctp bool, scratch *[]byte) (*outputLine, int64) {
	const maxRecord = 4096
	var timeout <-chan time.Time
	if sctp {
		deadline := time.NewTimer(2 * time.Millisecond)
		defer deadline.Stop()
		timeout = deadline.C
	}
	// TCP drains only data already queued. SCTP has a short batching
	// window to avoid creating one protocol record per packet.
	packed := false
	for len(line.wire) < maxRecord && (sctp || len(c.sendCh) > 0) {
		select {
		case <-timeout:
			return nil, messages
		case next := <-c.sendCh:
			if next == nil || !next.business() || next.frames != line.frames || len(next.wire) > maxRecord-len(line.wire) {
				return next, messages
			}
			line.packets = line.count() + next.count()
			if !packed {
				if *scratch == nil {
					*scratch = make([]byte, 0, maxRecord)
				}
				line.wire = append((*scratch)[:0], line.wire...)
				packed = true
			}
			line.wire = append(line.wire, next.wire...)
			if next.message {
				messages++
			}
		}
	}
	return nil, messages
}

// The destination is fixed before packing so a change to the UDP feed
// cannot turn several stream packets into one datagram.
type outputTarget struct {
	conn net.Conn
	udp  *udpServer
	addr netip.AddrPort
}

// writeLine sends comments on TCP and, when requested, business packets as one
// UDP datagram without CRLF. Only completed business writes count as packets.
func (c *clientSession) writeLine(out outputLine, dst outputTarget) error {
	line := out.wire
	conn, udp, target := dst.conn, dst.udp, dst.addr
	if conn == nil {
		return net.ErrClosed
	}
	business := out.business()
	var n int
	var err error
	counter := c.server.stats
	if business && udp != nil && !out.frames {
		n, err = udp.sendPacket(c, target, line[:len(line)-2])
		counter = &udp.stats
	} else {
		err = conn.SetWriteDeadline(time.Now().Add(30 * time.Second))
		if err == nil {
			if stream, ok := conn.(interface{ WriteLogin([]byte) (int, error) }); ok && out.login {
				n, err = stream.WriteLogin(line)
			} else {
				n, err = conn.Write(line)
			}
			if err == nil && n != len(line) {
				err = io.ErrShortWrite
			}
		}
	}
	if n > 0 {
		c.stats.AddSentBytes(uint64(n))
		counter.AddSentBytes(uint64(n))
		globalStats.AddSentBytes(uint64(n))
		c.lastTX.Store(time.Now().UnixNano())
	}
	if err == nil && business {
		c.stats.AddSentPackets(out.count())
		counter.AddSentPackets(out.count())
		globalStats.AddSentPackets(out.count())
	}
	return err
}

func (c *clientSession) noteClose(reason string) { c.closeReason.CompareAndSwap(nil, &reason) }

func (c *clientSession) disconnectReason() string {
	if reason := c.closeReason.Load(); reason != nil {
		return *reason
	}
	return "connection closed"
}
