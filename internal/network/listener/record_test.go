package listener

import (
	"bytes"
	"net"
	"testing"
	"time"
)

func TestSCTPWritesCompleteGroups(t *testing.T) {
	for _, binary := range []bool{false, true} {
		a, b := net.Pipe()
		defer b.Close()
		c := outputClient(a, 20)
		defer c.Close()
		c.listenerConfig = &listenerPort{Protocol: "sctp"}
		var payloads [][]byte
		for i := range 10 {
			line := append(bytes.Repeat([]byte{byte('A' + i)}, 500), '\r', '\n')
			payloads = append(payloads, line)
			part := outputLine{wire: line, message: i%2 == 0, frames: binary}
			if binary {
				part.packets = 2
			}
			if err := c.enqueue(part); err != nil {
				t.Fatal(err)
			}
		}
		if err := c.enqueue(outputLine{wire: []byte("# stop\r\n"), closeAfter: true}); err != nil {
			t.Fatal(err)
		}
		c.startWriter()
		_ = b.SetReadDeadline(time.Now().Add(time.Second))
		buf := make([]byte, 8192)
		for _, want := range [][]byte{bytes.Join(payloads[:8], nil), bytes.Join(payloads[8:], nil), []byte("# stop\r\n")} {
			n, err := b.Read(buf)
			if err != nil || !bytes.Equal(buf[:n], want) {
				t.Fatalf("record length %d, want %d: %v", n, len(want), err)
			}
		}
		waitOutput(t, c)
		want := uint64(10)
		if binary {
			want = 20
		}
		if c.outQBytes.Load() != 0 || c.msgRcpts.Load() != 5 || c.stats.Snapshot().SentPackets != want {
			t.Fatalf("wrong accounting: %d bytes, %d messages, %d packets", c.outQBytes.Load(), c.msgRcpts.Load(), c.stats.Snapshot().SentPackets)
		}
	}
}
