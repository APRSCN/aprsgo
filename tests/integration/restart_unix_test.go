//go:build unix

package integration

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/APRSCN/aprsgo/internal/is2"
	pb "github.com/APRSCN/aprsgo/internal/is2/aprsis2"
	"github.com/APRSCN/aprsutils"
)

func TestInPlaceRestartPreservesPartialInput(t *testing.T) {
	t.Run("directives", func(t *testing.T) { exerciseRestart(t, false) })
	t.Run("native", func(t *testing.T) { exerciseRestart(t, true) })
}

func exerciseRestart(t *testing.T, native bool) {
	dir := t.TempDir()
	textPort, binaryPort := reserveLocalPorts(t)
	cfg := fmt.Sprintf("ServerId TESTING\nPassCode 31421\nMyAdmin Test\nMyEmail test@example.invalid\nRunDir .\nListen A igate tcp 127.0.0.1 %d\nListen B is2fullfeed tcp 127.0.0.1 %d\n", textPort, binaryPort)
	base := "server.conf"
	filterReply := "# filters: b/SRC"
	if native {
		base = "server.yaml"
		filterReply = "# filter b/SRC active"
		cfg = fmt.Sprintf(`server:
  id: TESTING
  run_dir: .
  listeners:
    - {name: A, mode: igate, protocol: tcp, host: 127.0.0.1, port: %d}
    - {name: B, mode: fullfeed, protocol: tcp, host: 127.0.0.1, port: %d, is2: true}
`, textPort, binaryPort)
	}
	path := filepath.Join(dir, base)
	writeConfig := func(body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	writeConfig(cfg)
	proc := startTestServer(t, dir, serverBinary, base)
	tx := testDial(t, textPort)
	rx := testDial(t, binaryPort)
	input := bufio.NewReader(tx)
	expect := func(prefix string) {
		t.Helper()
		got, err := input.ReadString('\n')
		if err != nil || !strings.HasPrefix(got, prefix) {
			t.Fatalf("expected %q, got %q: %v", prefix, got, err)
		}
	}
	write := func(w io.Writer, data []byte) {
		t.Helper()
		if n, err := w.Write(data); err != nil || n != len(data) {
			t.Fatalf("wrote %d of %d: %v", n, len(data), err)
		}
	}
	frame := func(msg *pb.IS2Message) []byte {
		t.Helper()
		d, err := is2.Marshal(msg)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	receive := func(kind pb.IS2Message_Type) *pb.IS2Message {
		t.Helper()
		msg, err := is2.Read(rx)
		if err != nil || msg.Type != kind {
			t.Fatalf("expected %v, got %v: %v", kind, msg, err)
		}
		return msg
	}
	expect("# APRSGo ")
	write(tx, fmt.Appendf(nil, "user N5CAL-1 pass %d vers test 1 filter b/SRC\r\n", aprsutils.Passcode("N5CAL-1")))
	expect("# logresp N5CAL-1 verified")
	receive(pb.IS2Message_SERVER_SIGNATURE)
	write(rx, frame(&pb.IS2Message{Type: pb.IS2Message_LOGIN_REQUEST, LoginRequest: &pb.IS2LoginRequest{Username: "N5CAL-2", Password: "-1", AppName: "test", AppVersion: "1"}}))
	receive(pb.IS2Message_LOGIN_REPLY)

	// A rejected upgrade leaves existing sockets, PID and filters intact
	writeConfig(cfg + "Unsupported 1\n")
	if err := proc.Signal(syscall.SIGUSR2); err != nil {
		t.Fatal(err)
	}
	waitForFile(t, filepath.Join(dir, "server.log"), func(b []byte) bool { return bytes.Contains(b, []byte("live upgrade failed")) })
	write(tx, []byte("#filter?\r\n"))
	expect(filterReply)
	writeConfig(cfg)

	const original = "SRC>DST,qAR,N5CAL-1:>remember-me\x80  \r\n"
	write(tx, []byte(original))
	if packets := receive(pb.IS2Message_IS_PACKET).IsPacket; len(packets) != 1 || !bytes.Contains(packets[0].IsPacketData, []byte("remember-me")) {
		t.Fatalf("did not receive the initial packet: %v", packets)
	}
	for round, split := range []int{2, 7} {
		ping := frame(is2.Ping(pb.IS2KeepalivePing_REQUEST, uint32(round+11), []byte("opaque")))
		write(rx, ping[:split])
		write(tx, []byte("#is2-meta rx_snr_db=4.5\r\nSRC>DST,qAR,N5CAL-1:fragment-"))
		if err := proc.Signal(syscall.SIGUSR2); err != nil {
			t.Fatal(err)
		}
		ack := filepath.Join(dir, "liveupgrade.json.old")
		data := waitForFile(t, ack, func(b []byte) bool { return json.Valid(b) })
		var result struct {
			PID      int `json:"pid"`
			Restored int `json:"restored"`
		}
		if err := json.Unmarshal(data, &result); err != nil || result.PID != proc.Pid || result.Restored != 2 || bytes.Contains(data, []byte("N5CAL")) {
			t.Fatalf("unexpected upgrade result %q: %v", data, err)
		}
		if err := os.Remove(ack); err != nil {
			t.Fatal(err)
		}
		receive(pb.IS2Message_SERVER_SIGNATURE)
		write(rx, ping[split:])
		p := receive(pb.IS2Message_KEEPALIVE_PING).KeepalivePing
		if p.GetPingType() != pb.IS2KeepalivePing_REPLY || p.GetRequestId() != uint32(round+11) || string(p.GetRequestData()) != "opaque" {
			t.Fatalf("interrupted ping was not restored: %v", p)
		}
		write(tx, fmt.Appendf(nil, "%d\r\n#filter?\r\n", round))
		expect(filterReply)
		packets := receive(pb.IS2Message_IS_PACKET).IsPacket
		if len(packets) != 1 || string(packets[0].IsPacketData) != fmt.Sprintf("SRC>DST,qAR,N5CAL-1:fragment-%d", round) || packets[0].GetRxSnrDb() != 4.5 {
			t.Fatalf("partial APRS line or radio metadata lost: %v", packets)
		}
		if !native {
			// Directive mode resets the duplicate window on exec
			write(tx, []byte(original))
			packets = receive(pb.IS2Message_IS_PACKET).IsPacket
			if len(packets) != 1 || !bytes.Contains(packets[0].IsPacketData, []byte("remember-me")) {
				t.Fatalf("missing packet in new dupecheck window: %v", packets)
			}
			continue
		}
		// Suppress the original bytes and an altered path with trailing
		// spaces removed, then prove continued delivery with a fresh packet
		write(tx, []byte(original+"SRC>DST-2,qAR,N5CAL-1:>remember-me\x80\r\n"))
		write(tx, fmt.Appendf(nil, "SRC>DST,qAR,N5CAL-1:>fresh-%d\r\n", round))
		packets = receive(pb.IS2Message_IS_PACKET).IsPacket
		if len(packets) != 1 || !bytes.HasSuffix(packets[0].IsPacketData, fmt.Appendf(nil, ">fresh-%d", round)) {
			t.Fatalf("duplicate passed through after restart: %v", packets)
		}
	}
}
