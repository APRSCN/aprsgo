package listener

import (
	"bufio"
	"fmt"
	"net"
	"strings"
	"testing"

	"github.com/APRSCN/aprsgo/internal/dataplane"
	"github.com/APRSCN/aprsgo/internal/infra/config"
	"github.com/APRSCN/aprsgo/internal/infra/logger"
	"github.com/APRSCN/aprsutils"
	"github.com/APRSCN/aprsutils/client"
	"go.uber.org/zap"
)

func TestServerMessageCommandsStayLocal(t *testing.T) {
	for _, verified := range []bool{true, false} {
		t.Run(fmt.Sprint(verified), func(t *testing.T) {
			logger.L = zap.NewNop()
			config.Set(testConfig())
			dataplane.Default = dataplane.NewBus(20)
			traffic, unsub := dataplane.Default.Subscribe()
			defer unsub()
			srv, addr := startTestTCPServer(t, client.IGate)
			defer srv.Stop()
			conn, err := net.Dial("tcp", addr)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			r := bufio.NewReader(conn)
			_ = readLine(t, r, conn)
			pass := -1
			if verified {
				pass = aprsutils.Passcode("LOCAL")
			}
			_, _ = fmt.Fprintf(conn, "user LOCAL pass %d filter p/OLD\r\n", pass)
			_ = readLine(t, r, conn)
			_, _ = fmt.Fprint(conn, "#rubbishFILTER p/NEW\r\n")
			if got := readLine(t, r, conn); got != "# filter p/NEW active" {
				t.Fatal(got)
			}
			command := func(text, id string) (string, string) {
				t.Helper()
				_, _ = fmt.Fprintf(conn, "LOCAL>APRS::SERVER   :%s{%s\r\n", text, id)
				return readLine(t, r, conn), readLine(t, r, conn)
			}
			ack, reply := command("filter p/OZ/ZZ", "ax")
			if ack != "SERVER>APRS,TCPIP*,qAZ,TESTING::LOCAL    :ackax" || !strings.Contains(reply, ":filter p/OZ/ZZ active{") {
				t.Fatalf("command reply: %q / %q", ack, reply)
			}
			_, reply = command("filter /x", "bx")
			if !strings.Contains(reply, ":invalid filter:") {
				t.Fatal(reply)
			}
			_, reply = command("filter?", "cx")
			if !strings.Contains(reply, ":filter p/OZ/ZZ active{") {
				t.Fatal(reply)
			}
			for _, raw := range []string{
				"OTHER>APRS::SERVER   :filter b/BAD{dx",
				"LOCAL>APRS:}INNER>DST,NET,GATE::SERVER   :filter b/BAD{ex",
				"LOCAL>APRS::SERVER   :ackcx",
			} {
				_, _ = fmt.Fprint(conn, raw+"\r\n# hello\r\n")
				if got := readLine(t, r, conn); got != "# pong" {
					t.Fatal(got)
				}
			}
			_, reply = command("filter?", "fx")
			if !strings.Contains(reply, ":filter p/OZ/ZZ active{") {
				t.Fatal(reply)
			}
			select {
			case p := <-traffic:
				t.Fatalf("server command relayed: %s", p.Data.Raw)
			default:
			}
		})
	}
}
