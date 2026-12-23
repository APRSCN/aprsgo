package handler

import (
	"bytes"
	"compress/gzip"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/APRSCN/aprsgo/internal/dataplane"
	"github.com/APRSCN/aprsgo/internal/infra/config"
	"github.com/APRSCN/aprsgo/internal/infra/logger"
	"github.com/gofiber/fiber/v3"
	"go.uber.org/zap"
)

func testSetup() {
	logger.L = zap.NewNop()
	var c config.StaticConfig
	c.Server.ID = "TESTING"
	c.Server.BuffSize = 128
	config.Set(c)
	dataplane.Default = dataplane.NewBus(10)
}

// newTestApp builds the GoFiber app without the embedded UI (webFS nil).
func newTestApp() *fiber.App {
	return fiberAPP(nil)
}

func TestHTTPSubmitSuccess(t *testing.T) {
	testSetup()
	ch, unsub := dataplane.Default.Subscribe()
	defer unsub()

	app := newTestApp()

	// TEST has passcode 29939.
	body := "user TEST pass 29939 vers httptester 1.0\r\nTEST>APRS,TCPIP*:>http content\r\n"
	req := httptest.NewRequest("POST", "/", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/octet-stream")

	resp, err := app.Test(req, fiber.TestConfig{Timeout: 3 * time.Second})
	if err != nil {
		t.Fatalf("app.Test: %v", err)
	}
	if resp.StatusCode != 200 {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}

	select {
	case data := <-ch:
		foundQAC := false
		for _, hop := range data.Data.Path {
			if hop == "qAC" {
				foundQAC = true
			}
		}
		if !foundQAC {
			t.Errorf("expected qAC in path, got %v", data.Data.Path)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("packet not injected from HTTP submit")
	}
}

func TestHTTPSubmitWrongContentType(t *testing.T) {
	testSetup()
	app := newTestApp()

	req := httptest.NewRequest("POST", "/", strings.NewReader("x"))
	req.Header.Set("Content-Type", "text/plain")
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("app.Test: %v", err)
	}
	if resp.StatusCode != 400 {
		t.Errorf("status = %d, want 400 for wrong content-type", resp.StatusCode)
	}
}

func TestHTTPSubmitEnvelope(t *testing.T) {
	testSetup()
	app := newTestApp()
	for _, tc := range []struct {
		content, encoding string
		status            int
	}{
		{"text/plain; type=application/octet-stream", "", 400},
		{"application/octet-stream-extra", "", 400},
		{"application/octet-stream; broken", "", 400},
		{"application/octet-stream", "gzip", 415},
		{"application/octet-stream", "unknown", 415},
		{"Application/Octet-Stream; name=packet", "identity", 200},
	} {
		t.Run(tc.content+"-"+tc.encoding, func(t *testing.T) {
			const body = "user TEST pass 29939 vers httptester 1.0\r\nTEST>APRS,TCPIP*:>upload envelope\r\n"
			req := httptest.NewRequest("POST", "/", strings.NewReader(body))
			req.Header.Set("Content-Type", tc.content)
			if tc.encoding != "" {
				req.Header.Set("Content-Encoding", tc.encoding)
			}
			resp, err := app.Test(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != tc.status {
				t.Errorf("response %d, want %d", resp.StatusCode, tc.status)
			}
		})
	}
}

func TestHTTPSubmitBadPasscode(t *testing.T) {
	testSetup()
	app := newTestApp()

	body := "user TEST pass 1 vers t 1.0\r\nTEST>APRS:>x\r\n"
	req := httptest.NewRequest("POST", "/", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/octet-stream")
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("app.Test: %v", err)
	}
	if resp.StatusCode != 400 {
		t.Errorf("status = %d, want 400 for bad passcode", resp.StatusCode)
	}
}

func TestAPIPing(t *testing.T) {
	testSetup()
	app := newTestApp()

	req := httptest.NewRequest("GET", "/api/ping", nil)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("app.Test: %v", err)
	}
	if resp.StatusCode != 200 {
		t.Errorf("status = %d, want 200", resp.StatusCode)
	}
}

func TestRegionalGzipSubmit(t *testing.T) {
	testSetup()
	cfg := config.Get()
	cfg.Tier2 = true
	config.Set(cfg)
	app := newTestApp()
	ch, unsub := dataplane.Default.Subscribe()
	defer unsub()
	compress := func(s string) []byte {
		t.Helper()
		var b bytes.Buffer
		w := gzip.NewWriter(&b)
		if _, err := w.Write([]byte(s)); err != nil {
			t.Fatal(err)
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		return b.Bytes()
	}
	const body = "user TEST pass 29939 vers sw 1.0\rTEST>APRS:>gzip"
	valid := compress(body)
	damaged := bytes.Clone(valid)
	damaged[len(damaged)-1] ^= 1
	for _, data := range [][]byte{
		{1}, compress(""), damaged, valid[:len(valid)-2],
		compress(body + "\n" + strings.Repeat(" ", maxSubmitBody)),
		append(bytes.Clone(valid), compress(strings.Repeat(" ", maxSubmitBody))...),
		valid,
	} {
		req := httptest.NewRequest("POST", "/", bytes.NewReader(data))
		req.Header.Set("Content-Type", "application/octet-stream")
		req.Header.Set("Content-Encoding", "GZip")
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		want := 400
		if bytes.Equal(data, valid) {
			want = 200
		}
		if resp.StatusCode != want {
			t.Errorf("got %d, want %d", resp.StatusCode, want)
		}
	}
	select {
	case packet := <-ch:
		if packet.Data.Raw != "TEST>APRS,TCPIP*,qAO,TESTING:>gzip" {
			t.Fatal(packet.Data.Raw)
		}
	case <-time.After(time.Second):
		t.Fatal("no valid upload")
	}
}
