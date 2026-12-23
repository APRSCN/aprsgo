package listener

import (
	"errors"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/APRSCN/aprsgo/internal/metrics"
	"github.com/APRSCN/aprsgo/internal/pkg/historydb"
	"github.com/APRSCN/aprsutils/client"
)

func outputClient(conn net.Conn, capacity int) *clientSession {
	return &clientSession{conn: conn, sendCh: make(chan *outputLine, capacity), stats: new(metrics.Counters),
		server: newTCPServer(client.IGate, nil), courtesy: historydb.NewHeardList()}
}

type blockedOutputConn struct {
	net.Conn
	once    sync.Once
	entered chan struct{}
}

func (c *blockedOutputConn) Write(p []byte) (int, error) {
	c.once.Do(func() { close(c.entered) })
	return c.Conn.Write(p)
}

func waitOutput(t *testing.T, c *clientSession) {
	t.Helper()
	done := make(chan struct{})
	go func() { c.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("writer/close owner did not exit")
	}
}

func TestOutputOverflowInterruptsBlockedWriteWhileStateLocked(t *testing.T) {
	a, b := net.Pipe()
	defer b.Close()
	conn := &blockedOutputConn{Conn: a, entered: make(chan struct{})}
	c := outputClient(conn, 1)
	c.startWriter()
	defer c.Close()
	if err := c.Send("SRC>APRS:>first"); err != nil {
		t.Fatal(err)
	}
	<-conn.entered
	c.mu.Lock()
	err1 := c.Send("SRC>APRS:>queued")
	err2 := c.Send("SRC>APRS:>overflow")
	c.mu.Unlock()
	if err1 != nil || !errors.Is(err2, ErrOutputOverflow) {
		t.Fatalf("%v / %v", err1, err2)
	}
	waitOutput(t, c)
	if got := c.stats.Snapshot(); got.SentPackets != 0 || got.QueueOverflows != 1 || got.SendErrors != 1 || got.DroppedPackets != 3 {
		t.Fatal(got)
	}
	if c.outQBytes.Load() != 0 {
		t.Fatal("queue bytes leaked")
	}
}

type shortOutputConn struct{ net.Conn }

func (c shortOutputConn) Write(p []byte) (int, error) { return 3, nil }

func TestFailedMessageWriteDoesNotCommitRecipientOrSendPosition(t *testing.T) {
	a, b := net.Pipe()
	defer b.Close()
	c := outputClient(shortOutputConn{a}, 4)
	snap := deliverState{callSign: "MYCALL"}
	msg := parsePkt(t, "REMOTE>APRS::MYCALL   :hello")
	pos := parsePkt(t, "REMOTE>APRS:!4903.50N/07201.75W-")
	if err := c.deliverPacket(&snap, textPublication(msg)); err != nil {
		t.Fatal(err)
	}
	if err := c.deliverPacket(&snap, textPublication(pos)); err != nil {
		t.Fatal(err)
	}
	if c.shouldDeliver(&snap, &pos) {
		t.Fatal("queued courtesy not reserved")
	}
	c.startWriter()
	waitOutput(t, c)
	if got := c.stats.Snapshot(); got.SentBytes != 3 || got.SentPackets != 0 || got.SendErrors != 1 || got.DroppedPackets != 2 {
		t.Fatal(got)
	}
	if c.msgRcpts.Load() != 0 {
		t.Fatal("short write counted as message receipt")
	}
}

func TestMessageAndCourtesyFIFOCommitAfterWrite(t *testing.T) {
	a, b := net.Pipe()
	defer b.Close()
	c := outputClient(a, 4)
	snap := deliverState{callSign: "MYCALL"}
	msg := parsePkt(t, "REMOTE>APRS::MYCALL   :hello")
	pos := parsePkt(t, "REMOTE>APRS:!4903.50N/07201.75W-")
	if err := c.deliverPacket(&snap, textPublication(msg)); err != nil {
		t.Fatal(err)
	}
	if err := c.deliverPacket(&snap, textPublication(pos)); err != nil {
		t.Fatal(err)
	}
	if c.msgRcpts.Load() != 0 {
		t.Fatal("admission counted as write")
	}
	c.startWriter()
	_ = b.SetReadDeadline(time.Now().Add(time.Second))
	want := msg.Raw + "\r\n" + pos.Raw + "\r\n"
	got := make([]byte, len(want))
	if _, err := io.ReadFull(b, got); err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Fatalf("received %q", got)
	}
	c.Close()
	waitOutput(t, c)
	if c.msgRcpts.Load() != 1 || c.stats.Snapshot().SentPackets != 2 {
		t.Fatal(c.stats.Snapshot())
	}
}

func TestRejectedQueueDoesNotReserveCourtesy(t *testing.T) {
	c := outputClient(nil, 1)
	_ = c.Send("# occupied")
	p := parsePkt(t, "REMOTE>APRS::MYCALL   :hello")
	err := c.deliverPacket(&deliverState{callSign: "MYCALL"}, textPublication(p))
	if !errors.Is(err, ErrOutputOverflow) {
		t.Fatal(err)
	}
	if c.courtesy.Heard("REMOTE") || c.msgRcpts.Load() != 0 {
		t.Fatal("rejected message changed routing state")
	}
	c.Close()
}

func TestSharedClientLineKeepsSeparateBudgetsAndPacking(t *testing.T) {
	pub := textPublication(parsePkt(t, "REMOTE>APRS::MYCALL   :hello"))
	snap := deliverState{callSign: "MYCALL"}
	a, other := outputClient(nil, 2), outputClient(nil, 1)
	defer a.Close()
	defer other.Close()
	for _, c := range []*clientSession{a, other} {
		if err := c.deliverPacket(&snap, pub); err != nil {
			t.Fatal(err)
		}
	}
	first, second := <-a.sendCh, <-other.sendCh
	if first == second || &first.wire[0] != &second.wire[0] {
		t.Fatal("expected independent output records sharing the publication bytes")
	}
	const extra = "SRC>APRS:>another"
	if err := a.Send(extra); err != nil {
		t.Fatal(err)
	}
	var scratch []byte
	held, _ := a.packStream(first, 1, false, &scratch)
	want := pub.Data.Raw + "\r\n"
	if held != nil || string(first.wire) != want+extra+"\r\n" || string(second.wire) != want {
		t.Fatal("packing changed the second client's data")
	}
	if a.outQBytes.Load() != int64(len(first.wire)) || other.outQBytes.Load() != int64(len(want)) {
		t.Fatal("shared payload was not charged independently")
	}
}

func TestQueuedOutputCoalescesOnlyAdjacentStreamData(t *testing.T) {
	a, b := net.Pipe()
	defer b.Close()
	c := outputClient(a, 8)
	defer c.Close()
	for _, line := range []string{"SRC>DST:>first", "SRC>DST:>second", "# pong", "SRC>DST:>last"} {
		if err := c.Send(line); err != nil {
			t.Fatal(err)
		}
	}
	c.startWriter()
	if err := b.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 4096)
	for _, want := range []string{"SRC>DST:>first\r\nSRC>DST:>second\r\n", "# pong\r\n", "SRC>DST:>last\r\n"} {
		n, err := b.Read(buf)
		if err != nil || string(buf[:n]) != want {
			t.Fatalf("stream write = %q, want %q: %v", buf[:n], want, err)
		}
	}
	c.Close()
	waitOutput(t, c)
	if got := c.stats.Snapshot(); got.SentPackets != 3 || got.DroppedPackets != 0 || c.outQBytes.Load() != 0 {
		t.Fatalf("batch accounting: %+v", got)
	}
}

func TestOutputBudgetIncludesInFlightBytes(t *testing.T) {
	a, b := net.Pipe()
	defer b.Close()
	blocked := &blockedOutputConn{Conn: a, entered: make(chan struct{})}
	c := outputClient(blocked, 32)
	const line = "TEST>APRS:>payload"
	c.outputBudget = int64(2*(len(line)+2) - 1)
	c.startWriter()
	defer c.Close()
	if err := c.Send(line); err != nil {
		t.Fatal(err)
	}
	select {
	case <-blocked.entered:
	case <-time.After(time.Second):
		t.Fatal("writer did not start")
	}
	if err := c.Send(line); !errors.Is(err, ErrOutputOverflow) {
		t.Fatalf("accepted bytes beyond budget: %v", err)
	}
	waitOutput(t, c)
	if got := c.stats.Snapshot(); got.DroppedPackets != 2 || got.QueueOverflows != 1 || c.outQBytes.Load() != 0 {
		t.Fatalf("incorrect overflow accounting: %+v", got)
	}
}

// Capture the transport operation as well as its content. A separate
// notification after a plain Write races a peer that already saw logresp
type handshakeConn struct {
	net.Conn
	ordered  []string
	ordinary []string
}

func (c *handshakeConn) WriteLogin(p []byte) (int, error) {
	c.ordered = append(c.ordered, string(p))
	return len(p), nil
}

func (c *handshakeConn) Write(p []byte) (int, error) {
	c.ordinary = append(c.ordinary, string(p))
	return len(p), nil
}

func TestLoginReplyUsesTransportHandshake(t *testing.T) {
	local, remote := net.Pipe()
	defer local.Close()
	defer remote.Close()
	conn := &handshakeConn{Conn: local}
	c := outputClient(conn, 3)
	for _, line := range []outputLine{
		{wire: []byte("# banner\r\n")},
		{wire: []byte("# logresp TEST verified, server HUB\r\n"), login: true},
		{wire: []byte("SRC>APRS:>after login\r\n")},
	} {
		if err := c.writeLine(line, outputTarget{conn: conn}); err != nil {
			t.Fatal(err)
		}
	}
	if len(conn.ordered) != 1 || conn.ordered[0] != "# logresp TEST verified, server HUB\r\n" ||
		len(conn.ordinary) != 2 || conn.ordinary[0] != "# banner\r\n" || conn.ordinary[1] != "SRC>APRS:>after login\r\n" {
		t.Fatalf("handshakes %q, regular writes %q", conn.ordered, conn.ordinary)
	}
}
