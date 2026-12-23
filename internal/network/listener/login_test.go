package listener

import (
	"bufio"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/APRSCN/aprsgo/internal/dataplane"
	"github.com/APRSCN/aprsgo/internal/infra/config"
	"github.com/APRSCN/aprsgo/internal/infra/logger"
	"github.com/APRSCN/aprsutils/client"
	"go.uber.org/zap"
)

func TestLoginParsing(t *testing.T) {
	for _, tc := range []struct {
		line            string
		valid, verified bool
	}{
		{"user TEST1 pass 17907", true, true},
		{"USER\ttest1\tPASS\t17907\tVERS app 1", true, true},
		{"user TEST1 pass -1", true, false},
		{"user TEST1", true, false},
		{"user TEST1 pass garbage", true, false},
		{"user TEST1 pass 18446744073709569523", true, false},
		{"user TEST1 pass 17907 vers pass 1", true, true},
		{"user TEST1 pass 17907 vers MyApp filter r/0/0/0", false, false},
		{"user TEST1 pass 17907 pass -1", false, false},
		{"user TEST1 pass", false, false},
		{"user TE/ST pass 1", false, false},
		{"user ABCDEFGHIJ pass 1", false, false},
		{"user TEST1 pass 17907\ruser OTHER pass 1", false, false},
	} {
		r, err := parseLogin(tc.line)
		if (err == nil) != tc.valid {
			t.Errorf("%q: error = %v", tc.line, err)
			continue
		}
		if err == nil && r.verified() != tc.verified {
			t.Errorf("%q: verified = %v", tc.line, r.verified())
		}
	}
}

func TestRepeatedLoginPreservesIdentity(t *testing.T) {
	logger.L = zap.NewNop()
	config.Set(testConfig())
	dataplane.Default = dataplane.NewBus(10)
	ch, unsub := dataplane.Default.Subscribe()
	defer unsub()
	srv, addr := startTestTCPServer(t, client.Fullfeed)
	defer srv.Stop()
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	r := bufio.NewReader(c)
	_ = readLine(t, r, c)
	_, _ = fmt.Fprint(c, "user TEST1 pass 17907 filter /x\r\n")
	if got := readLine(t, r, c); !strings.HasPrefix(got, "# invalid filter:") {
		t.Fatal(got)
	}
	_, _ = fmt.Fprint(c, "user TEST1 pass 17907\r\n")
	if got := readLine(t, r, c); got != "# logresp TEST1 verified, server TESTING" {
		t.Fatal(got)
	}
	_, _ = fmt.Fprint(c, "user OTHER pass -1\r\nTEST1>APRS:>original identity\r\n")
	if got := readLine(t, r, c); got != "# already logged in" {
		t.Fatal(got)
	}
	select {
	case pkt := <-ch:
		if pkt.Origin.Name != "TEST1" || !strings.Contains(pkt.Data.Raw, ",qAC,TESTING:") {
			t.Fatalf("identity changed: %+v", pkt)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("original identity stopped forwarding")
	}
}

func TestUnverifiedLoginCannotKickVerifiedClient(t *testing.T) {
	logger.L = zap.NewNop()
	config.Set(testConfig())
	dataplane.Default = dataplane.NewBus(10)
	srv, addr := startTestTCPServer(t, client.Fullfeed)
	defer srv.Stop()
	connect := func(pass string) (net.Conn, *bufio.Reader) {
		c, err := net.Dial("tcp", addr)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Close() })
		r := bufio.NewReader(c)
		_ = readLine(t, r, c)
		_, _ = fmt.Fprintf(c, "user TEST1 pass %s\r\n", pass)
		status := "unverified"
		if pass == "17907" {
			status = "verified"
		}
		if got := readLine(t, r, c); got != "# logresp TEST1 "+status+", server TESTING" {
			t.Fatal(got)
		}
		return c, r
	}
	verified, vr := connect("17907")
	unverified, ur := connect("-1")
	// A command response on the second session confirms login handling completed.
	_, _ = fmt.Fprint(unverified, "# hello\r\n")
	if got := readLine(t, ur, unverified); got != "# pong" {
		t.Fatal(got)
	}
	_, _ = fmt.Fprint(verified, "# hello\r\n")
	if got := readLine(t, vr, verified); got != "# pong" {
		t.Fatal(got)
	}
}

func TestSubmitHonorsLoginPolicy(t *testing.T) {
	cfg := testConfig()
	cfg.Server.DisallowLoginCall = []string{"TEST*"}
	config.Set(cfg)
	defer config.Set(testConfig())
	for _, src := range []SubmitSource{SubmitHTTP, SubmitUDP} {
		if _, err := SubmitEnvelope("user TEST1 pass 17907\r\nTEST1>APRS:>policy\r\n", src); err == nil {
			t.Fatal("blocked login accepted")
		}
		if err := ProcessSubmit("TEST1", true, "TEST1>APRS:>policy", src); err == nil {
			t.Fatal("direct submit bypassed login policy")
		}
		if err := ProcessSubmit("OTHER", false, "OTHER>APRS:>unverified", src); err == nil {
			t.Fatal("unverified submit accepted")
		}
	}
}
