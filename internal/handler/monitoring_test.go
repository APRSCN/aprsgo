package handler

import (
	"compress/gzip"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/APRSCN/aprsgo/internal/infra/config"
	"github.com/APRSCN/aprsgo/internal/metrics"
	"github.com/APRSCN/aprsgo/internal/network/listener"
	"github.com/APRSCN/aprsgo/internal/network/uplink"
	"github.com/gofiber/fiber/v3"
)

func monitorGet(t *testing.T, app *fiber.App, path string, want int) []byte {
	t.Helper()
	r, err := app.Test(httptest.NewRequest("GET", path, nil))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	body, err := io.ReadAll(r.Body)
	if err != nil || r.StatusCode != want {
		t.Fatalf("%s: %d, want %d: %v", path, r.StatusCode, want, err)
	}
	return body
}

func TestConcurrentStatusSharesWorkOnlyWithinOneGeneration(t *testing.T) {
	var limit httpLimit
	calls := 0
	render := func() ([]byte, error) {
		calls++
		return []byte("visible"), nil
	}
	before := limit.statusReport(render)
	overlap := limit.statusReport(render)
	if before != overlap {
		t.Fatal("overlapping requests scheduled two client list walks")
	}
	limit.set(config.StaticConfig{})
	newer := limit.statusReport(func() ([]byte, error) { return []byte("hidden"), nil })
	if newer == before {
		t.Fatal("reused report after a visibility change")
	}
	for _, job := range []*statusReport{before, overlap} {
		if b, err := job.result(); err != nil || string(b) != "visible" {
			t.Fatal(string(b), err)
		}
	}
	if calls != 1 || limit.statusReport(render) != newer {
		t.Fatal("old requests rendered twice or removed a newer report")
	}
	if b, err := newer.result(); err != nil || string(b) != "hidden" {
		t.Fatal(string(b), err)
	}
	failure := errors.New("report encoding failed")
	next := limit.statusReport(func() ([]byte, error) { return nil, failure })
	if _, err := next.result(); !errors.Is(err, failure) || limit.status.Load() != nil {
		t.Fatal("cached a previous report or an encoding failure")
	}
}

func TestMonitorContentNegotiation(t *testing.T) {
	testSetup()
	app := newTestApp()
	for _, tc := range []struct {
		accept, cache, encoding string
	}{
		{"", "", ""},
		{"gzip", "", "gzip"},
		{"gzip;q=0", "", ""},
		{"gzip", "no-transform", ""},
	} {
		req := httptest.NewRequest("GET", "/status.json", nil)
		req.Header.Set("Accept-Encoding", tc.accept)
		req.Header.Set("Cache-Control", tc.cache)
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		if got := res.Header.Get("Content-Encoding"); got != tc.encoding || !strings.Contains(res.Header.Get("Vary"), "Accept-Encoding") {
			t.Errorf("for %+v got encoding %q and vary %q", tc, got, res.Header.Get("Vary"))
		}
		var input io.Reader = res.Body
		if res.Header.Get("Content-Encoding") == "gzip" {
			z, err := gzip.NewReader(res.Body)
			if err != nil {
				t.Fatal(err)
			}
			defer z.Close()
			input = z
		}
		data, err := io.ReadAll(input)
		res.Body.Close()
		if err != nil || !json.Valid(data) {
			t.Fatalf("invalid status response: %v", err)
		}
	}
}

func TestMonitoringErrorSeries(t *testing.T) {
	testSetup()
	doc := monitorGet(t, newTestApp(), "/status.json", http.StatusOK)
	var response struct {
		Errors []string `json:"rx_errs"`
		Totals struct {
			TCP  []uint64 `json:"tcp_rx_errs"`
			UDP  []uint64 `json:"udp_rx_errs"`
			SCTP []uint64 `json:"sctp_rx_errs"`
		} `json:"totals"`
	}
	if err := json.Unmarshal(doc, &response); err != nil {
		t.Fatal(err)
	}
	if strings.Join(response.Errors, ",") != "unknown,q_drop" || len(response.Totals.TCP) != 2 || len(response.Totals.UDP) != 2 || len(response.Totals.SCTP) != 2 {
		t.Errorf("missing or inconsistent monitoring series %+v", response)
	}
	in := metrics.Statistics{ReceivedErrors: 3, ReceivedQDrop: 4}
	ports := []listener.ListenerSnapshot{{Protocol: "tcp", Stats: in}, {Protocol: "udp", Stats: in}}
	ups := []uplink.Info{{Protocol: "tcp", Stats: in}}
	got := monitorTotals(ports, ups, nil)
	if got["tcp_pkts_ign"] != 14 || got["udp_pkts_ign"] != 7 || flow(in).Ignored != 7 {
		t.Fatalf("missing Q drops in monitoring totals: %v", got)
	}
	status := statusTotals(got, 1000)
	if status["tcp_rx_errs"] != [2]uint64{6, 8} || status["udp_rx_errs"] != [2]uint64{3, 4} {
		t.Fatal("unexpected transport error buckets")
	}
}

func TestStatusEmailVisibility(t *testing.T) {
	testSetup()
	cfg := config.Get()
	cfg.Admin.Name = "Operator"
	cfg.Admin.Email = "operator@example.invalid"
	app := newTestApp()

	type contact struct{ Admin, Email string }
	for _, show := range []bool{false, true, false} {
		cfg.Server.ShowEmail = show
		config.Set(cfg)
		want := contact{Admin: cfg.Admin.Name}
		if show {
			want.Email = cfg.Admin.Email
		}
		var dashboard struct{ Data struct{ Server contact } }
		var monitor struct{ Server contact }
		if err := json.Unmarshal(monitorGet(t, app, "/api/status", http.StatusOK), &dashboard); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(monitorGet(t, app, "/status.json", http.StatusOK), &monitor); err != nil {
			t.Fatal(err)
		}
		if dashboard.Data.Server != want || monitor.Server != want {
			t.Errorf("show_email=%t: dashboard %+v, monitor %+v, want %+v", show, dashboard.Data.Server, monitor.Server, want)
		}
	}
}

func TestHealthAndStatus(t *testing.T) {
	testSetup()
	cfg := config.Get()
	cfg.Admin.Email = "do-not-publish@example.invalid"
	cfg.Server.Uplinks = []config.UplinkConfig{{Mode: "full", Host: "test.invalid", Port: 10152, Protocol: "tcp"}}
	config.Set(cfg)
	app := newTestApp()
	monitorGet(t, app, "/healthz", http.StatusOK)
	monitorGet(t, app, "/readyz", http.StatusServiceUnavailable)
	body := monitorGet(t, app, "/status.json", http.StatusOK)
	var doc struct {
		Memory memoryStatus
		Alarms []struct {
			Err             string
			Start, Set, End int64
		}
	}
	if strings.Contains(string(body), cfg.Admin.Email) || json.Unmarshal(body, &doc) != nil || len(doc.Alarms) != 1 {
		t.Fatal("missing or malformed upstream alarm, or private contact details exposed")
	}
	if m := doc.Memory; m.HeapBytes == 0 || m.HeapGoal == 0 || m.PositionLimit <= 0 || m.KeyLimit <= 0 || m.IGateLimit <= 0 {
		t.Fatalf("missing process memory or cache limits: %+v", m)
	}
	a := doc.Alarms[0]
	if a.Err != "no_uplink" || a.Set != 1 || a.Start <= 0 || a.End <= a.Start {
		t.Fatal("incorrect alarm fields")
	}
	cfg.Server.Uplinks = nil
	config.Set(cfg)
	monitorGet(t, app, "/readyz", http.StatusOK)
	body = monitorGet(t, app, "/status.json", http.StatusOK)
	if json.Unmarshal(body, &doc) != nil || len(doc.Alarms) != 0 {
		t.Fatal("alarm left active")
	}
}

func TestMonitoringSeries(t *testing.T) {
	testSetup()
	cfg := config.Get()
	var limit httpLimit
	limit.set(cfg)
	app := application(nil, combinedPort, &limit)
	type result struct {
		Gauge, Interval int
		Values          [][2]float64
	}
	var series result
	body := monitorGet(t, app, "/counterdata?totals.clients", 200)
	if json.Unmarshal(body, &series) != nil || series.Gauge != 1 || series.Interval != 60 || len(series.Values) != 1 {
		t.Errorf("initial gauge: %s", body)
	}
	cfg.Server.StatsInterval = 5
	limit.set(cfg)
	series = result{}
	body = monitorGet(t, app, "/counterdata?totals.tcp_bytes_rx", 200)
	if json.Unmarshal(body, &series) != nil || series.Gauge != 0 || series.Interval != 5 || len(series.Values) != 0 {
		t.Errorf("new counter: %s", body)
	}
	monitorGet(t, app, "/counterdata?unknown", 404)
}

func TestHTTPRoleSwitchOnBoundPort(t *testing.T) {
	testSetup()
	cfg := config.Get()
	ep := config.Endpoint{Host: "127.0.0.1"}
	cfg.Server.HTTPStatus = []config.Endpoint{ep}
	config.Set(cfg)
	server, err := Run(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Shutdown(2 * time.Second)
	addr := server.ports[binding{ep, statusPort}].Addr().String()
	client := &http.Client{Timeout: time.Second}
	defer client.CloseIdleConnections()
	get := func(want int) {
		t.Helper()
		res, err := client.Get("http://" + addr + "/readyz")
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		_, _ = io.Copy(io.Discard, res.Body)
		if res.StatusCode != want {
			t.Fatalf("role mismatch: %d", res.StatusCode)
		}
	}
	get(200)
	cfg.Server.HTTPStatus = nil
	cfg.Server.HTTPUpload = []config.Endpoint{ep}
	_, rollback, err := server.PrepareReload(cfg)
	if err != nil {
		t.Fatal(err)
	}
	get(200)
	rollback()
	get(200)
	commit, _, err := server.PrepareReload(cfg)
	if err != nil {
		t.Fatal(err)
	}
	commit()
	get(404)
	if server.ports[binding{ep, uploadPort}].Addr().String() != addr {
		t.Fatal("socket was replaced")
	}
}
