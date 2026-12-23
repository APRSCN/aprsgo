package uplink

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"testing"
	"time"

	"github.com/APRSCN/aprsgo/internal/is2"
	pb "github.com/APRSCN/aprsgo/internal/is2/aprsis2"
	"github.com/APRSCN/aprsutils/client"
)

func TestPausedBinaryUplink(t *testing.T) {
	payload := []byte("opaque\x00ping")
	frame, err := is2.Marshal(is2.Ping(pb.IS2KeepalivePing_REQUEST, 123, payload))
	if err != nil {
		t.Fatal(err)
	}
	// Interrupt the header, payload and trailing terminator in turn
	for _, cut := range []int{1, 3, 4, len(frame) / 2, len(frame) - 1} {
		for _, adopt := range []bool{false, true} {
			t.Run(fmt.Sprintf("cut=%d/adopt=%t", cut, adopt), func(t *testing.T) {
				testFrameRestart(t, frame, payload, cut, adopt)
			})
		}
	}
}

func testFrameRestart(t *testing.T, frame, payload []byte, cut int, adopt bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	start := func(s client.StreamState) (*client.Client, net.Conn) {
		t.Helper()
		local, remote := net.Pipe()
		t.Cleanup(func() { _ = remote.Close(); _ = local.Close() })
		if err := remote.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
			t.Fatal(err)
		}
		s.Conn = local
		b := &binaryUplink{seq: 42}
		c := client.NewClient("LEAF", "0", client.Fullfeed, client.TCP, "unused", 10152,
			client.WithRetryTimes(0), client.WithRequireVerified(true), client.WithStreamFraming(b))
		b.c = c
		if err := c.AdoptStream(ctx, s); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close(); c.Wait() })
		return c, remote
	}
	c, hub := start(client.StreamState{Local: "pipe", Remote: "pipe", Call: "LEAF", ServerID: "HUB", Since: time.Now(), Binary: true})
	if _, err := hub.Write(frame[:cut]); err != nil {
		t.Fatal(err)
	}
	saved, resume, err := c.PauseInput(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer resume()
	if !bytes.Equal(saved.Pending, frame[:cut]) {
		t.Fatalf("saved %x, expected %x", saved.Pending, frame[:cut])
	}
	if adopt {
		c.Close()
		c.Wait()
		_, hub = start(saved)
	} else {
		resume()
	}
	if _, err = hub.Write(frame[cut:]); err != nil {
		t.Fatal(err)
	}
	reply, err := is2.Read(hub)
	if err != nil {
		t.Fatal(err)
	}
	ping := reply.KeepalivePing
	if reply.Sequence != 43 || ping.GetPingType() != pb.IS2KeepalivePing_REPLY || ping.RequestId != 123 || !bytes.Equal(ping.RequestData, payload) {
		t.Fatalf("unexpected response %v", reply)
	}
}
