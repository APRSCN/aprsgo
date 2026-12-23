//go:build linux && interop

package integration

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/APRSCN/aprsutils"
)

// TestRegionalSoak drives a separate hub and a guarded regional server.
// The synthetic hub alias is supplied by the isolated container's hosts file.
func TestRegionalSoak(t *testing.T) {
	runRegional(t, uninterrupted)
}

// TestRegionalUpgrade restarts the node between complete input bursts
// without reconnecting the subscribers or resetting their expected sequence.
func TestRegionalUpgrade(t *testing.T) {
	runRegional(t, pausedUpgrade)
}

// TestRegionalLiveUpgrade leaves the source ticker running through exec.
// Every subscriber must receive the complete expected sequence on its
// original socket, including bursts sent during the handoff.
func TestRegionalLiveUpgrade(t *testing.T) {
	runRegional(t, liveUpgrade)
}

type exercise int

const (
	uninterrupted exercise = iota
	pausedUpgrade
	liveUpgrade
)

func runRegional(t *testing.T, mode exercise) {
	t.Helper()
	arg := os.Getenv("APRSGO_TEST_SOAK_SECONDS")
	if arg == "" {
		t.Skip("opt in with APRSGO_TEST_SOAK_SECONDS")
	}
	seconds, err := strconv.Atoi(arg)
	if err != nil || seconds < 5 || seconds > 86400 {
		t.Fatal("choose a duration from 5 to 86400 seconds")
	}
	clients := 512
	if raw := os.Getenv("APRSGO_TEST_CLIENTS"); raw != "" {
		clients, err = strconv.Atoi(raw)
		if err != nil || clients < 1 || clients > 4096 {
			t.Fatal("choose 1 to 4096 clients")
		}
	}
	ref := isolatedHub(t)
	leaf := interopServer{dir: t.TempDir(), id: "TESTLEAF", port: 14580, monitor: 14501}
	hub := interopServer{dir: t.TempDir(), id: "TESTHUB", exe: ref}
	hub.port, hub.monitor = reserveLocalPorts(t)
	linkPort, _ := reserveLocalPorts(t)
	hub.extra = fmt.Sprintf("Listen Link is2fullfeed tcp 127.0.0.1 %d\n", linkPort)
	hub.start(t)
	source := hub.station(t, "TXGO-1")
	cfg := fmt.Sprintf("ServerId %s\nPassCode %d\nMyAdmin Lab\nMyEmail lab@radio.internal\nRunDir .\nWorkerThreads 3\nMaxClients %d\nListen Client igate tcp 0.0.0.0 14580 maxclients %d\nHTTPStatus 127.0.0.1 14501\nUplink Hub full tcp hub.radio.internal %d is2\n", leaf.id, aprsutils.Passcode(leaf.id), clients+16, clients+16, linkPort)
	path := filepath.Join(leaf.dir, "server.conf")
	if err := os.WriteFile(path, []byte(cfg), 0600); err != nil {
		t.Fatal(err)
	}
	proc := startTestServer(t, leaf.dir, serverBinary, "server.conf", "-tier2")
	leaf.awaitLink(t, hub.id, "is2")
	deadline := time.Now().Add(time.Duration(seconds+45) * time.Second)
	if err := source.conn.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	rounds := seconds * roundsPerSecond
	load := newSoak(t, clients, rounds)
	if mode == pausedUpgrade {
		load.halfway = make(chan struct{}, clients)
	}
	for i := range clients {
		load.connect(t, i, leaf.port, deadline)
	}
	status := load.monitor(t, clients)
	t.Logf("start clients=%d rounds=%d heap=%d", clients, rounds, status.Memory.Heap)
	ticker := time.NewTicker(time.Second / roundsPerSecond)
	defer ticker.Stop()
	start := time.Now()
	afterRestart := rounds
	var signalTime time.Time
	for round := range rounds {
		select {
		case err := <-load.failures:
			t.Fatal(err)
		case <-t.Context().Done():
			t.Fatal(t.Context().Err())
		case <-ticker.C:
		}
		if round == rounds/3 {
			if err := os.WriteFile(path, []byte(cfg+"StatsInterval 5s\n"), 0600); err != nil {
				t.Fatal(err)
			}
			if err := proc.Signal(syscall.SIGUSR1); err != nil {
				t.Fatal(err)
			}
		}
		if mode == liveUpgrade && round == rounds/2 {
			signalTime = time.Now()
			if err := proc.Signal(syscall.SIGUSR2); err != nil {
				t.Fatal(err)
			}
		}
		if mode == pausedUpgrade && round == rounds/2 {
			load.await(t, load.halfway)
			before := load.monitor(t, clients)
			if before.Dupecheck.Unique != round*soakSources || before.Uplinks[0].Started != status.Uplinks[0].Started {
				t.Fatalf("inconsistent pre-upgrade status: %+v", before)
			}
			resumed := load.restart(t, proc, leaf, hub.id)
			if resumed.Uplinks[0] != status.Uplinks[0] {
				t.Fatal("upgrade replaced the hub connection")
			}
			afterRestart = rounds - round
		}
		if err := load.send(source.conn, round); err != nil {
			t.Fatal(err)
		}
		if round > 0 && round%300 == 0 && (signalTime.IsZero() || time.Since(signalTime) > 5*time.Second) {
			current := load.monitor(t, clients)
			t.Logf("round=%d received=%d heap=%d", round, current.Dupecheck.Unique, current.Memory.Heap)
		}
	}
	waitForFile(t, filepath.Join(leaf.dir, "server.log"), func(log []byte) bool { return bytes.Contains(log, []byte("New configuration read successfully")) })
	load.await(t, load.finished)
	if mode == liveUpgrade {
		load.checkLiveUpgrade(t, proc, leaf, signalTime)
	}
	after := load.monitor(t, clients)
	if after.Uplinks[0] != status.Uplinks[0] || after.Uplinks[0].Address == "" {
		t.Fatal("primary connection changed unexpectedly")
	}
	// The process-local counter resets at exec. During a live transition
	// the exact cut is unknown. Each receiver still checks every packet
	if mode != liveUpgrade && after.Dupecheck.Unique != afterRestart*soakSources {
		t.Fatalf("unexpected packet count: %+v", after.Dupecheck)
	}
	if load.mixed {
		minimum := 20 * min((rounds+9)/10, 10000)
		if after.Memory.Positions < minimum {
			t.Fatalf("missing station history: %d, want at least %d", after.Memory.Positions, minimum)
		}
		t.Logf("mixed traffic positions=%d", after.Memory.Positions)
	}
	load.reportLatency(t, mode)
	slices.Sort(load.latencies)
	t.Logf("duration=%s clients=%d ingress=%d verified_deliveries=%d peak_sampled_heap=%d last_heap=%d latency_p50=%s p99=%s max=%s", time.Since(start).Round(time.Millisecond), clients, rounds*soakSources, load.deliveries.Load(), load.peakHeap, after.Memory.Heap, load.latencies[rounds/2], load.latencies[rounds*99/100], load.latencies[rounds-1])
}

const (
	soakSources     = 24
	roundsPerSecond = 10
)

// Separate the first five seconds after each signal from steady traffic.
// Keep the peak's sequence number so stalls can be correlated with the
// sender's schedule and the status samples before sorting all observations
func (l *soak) reportLatency(t *testing.T, mode exercise) {
	t.Helper()
	n := len(l.latencies)
	reload, restart := n/3, n/2
	if mode == uninterrupted {
		restart = n
	}
	window := 5 * roundsPerSecond
	report := func(phase string, first, end int) {
		if first >= end {
			return
		}
		samples := slices.Clone(l.latencies[first:end])
		maxAt := first
		var gap time.Duration
		for i := first; i < end; i++ {
			if l.latencies[i] <= 0 {
				t.Fatalf("missing or invalid latency at round %d", i)
			}
			if l.latencies[i] > l.latencies[maxAt] {
				maxAt = i
			}
			if i > 0 {
				gap = max(gap, time.Duration(l.sent[i].Load()-l.sent[i-1].Load()))
			}
		}
		slices.Sort(samples)
		t.Logf("phase=%s samples=%d p99=%s max=%s peak_round=%d longest_send_gap=%s",
			phase, len(samples), samples[len(samples)*99/100], l.latencies[maxAt], maxAt, gap)
	}
	report("initial", 0, reload)
	report("reload", reload, min(restart, reload+window))
	report("reloaded", min(restart, reload+window), restart)
	report("upgrade", restart, min(n, restart+window))
	report("upgraded", min(n, restart+window), n)
}

type soak struct {
	mixed      bool
	conns      []net.Conn
	wg         sync.WaitGroup
	failures   chan error
	finished   chan struct{}
	halfway    chan struct{}
	deliveries atomic.Int64
	sent       []atomic.Int64
	latencies  []time.Duration
	peakHeap   uint64
	httpClient *http.Client
}

func newSoak(t *testing.T, clients, rounds int) *soak {
	traffic := os.Getenv("APRSGO_TEST_TRAFFIC")
	if traffic != "" && traffic != "status" && traffic != "mixed" {
		t.Fatal("choose status or mixed traffic")
	}
	l := &soak{mixed: traffic == "mixed", failures: make(chan error, clients), finished: make(chan struct{}, clients), sent: make([]atomic.Int64, rounds), latencies: make([]time.Duration, rounds),
		httpClient: &http.Client{Timeout: 4 * time.Second, Transport: &http.Transport{}}}
	t.Cleanup(func() {
		l.httpClient.CloseIdleConnections()
		for _, c := range l.conns {
			_ = c.Close()
		}
		l.wg.Wait()
	})
	return l
}

func (l *soak) connect(t *testing.T, i, port int, deadline time.Time) {
	t.Helper()
	c := testDial(t, port)
	if err := c.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	l.conns = append(l.conns, c)
	call := fmt.Sprintf("R%06d", i)
	spec, expected := l.recipients(i)
	if _, err := fmt.Fprintf(c, "user %s pass -1 vers lab 1 filter %s\r\n", call, spec); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(c)
	for {
		s, err := reader.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(s, "# logresp "+call+" unverified, server TESTLEAF") {
			break
		}
		if !strings.HasPrefix(s, "# APRSGo ") {
			t.Fatalf("login %d: %q", i, s)
		}
	}
	l.wg.Go(func() {
		if err := l.verify(reader, i, expected); err != nil {
			l.failures <- fmt.Errorf("receiver %d: %w", i, err)
			return
		}
		l.finished <- struct{}{}
	})
}

func (l *soak) recipients(i int) (string, []int) {
	if l.mixed {
		return mixedRecipients(i)
	}
	switch i % 16 {
	case 0:
		return "p/SRC", sourceRange(0, soakSources)
	case 1:
		return "t/s", sourceRange(0, soakSources)
	default:
		return fmt.Sprintf("b/SRC%02d", i%soakSources), []int{i % soakSources}
	}
}

func (l *soak) line(source, round int) string {
	if l.mixed {
		return mixedLine(source, round)
	}
	return fmt.Sprintf("SRC%02d>APRS,qAR,TXGO-1:>sequence-%09d\r\n", source, round)
}

func (l *soak) send(w io.Writer, round int) error {
	var b strings.Builder
	for i := range soakSources {
		line := l.line(i, round)
		b.WriteString(line)
		if i%12 == 0 {
			b.WriteString(strings.Replace(line, ",qAR", ",DIGI*,qAR", 1))
		}
	}
	l.sent[round].Store(time.Now().UnixNano())
	_, err := io.WriteString(w, b.String())
	return err
}

func (l *soak) verify(reader *bufio.Reader, i int, expected []int) error {
	var total int64
	for round := range l.sent {
		for _, n := range expected {
			for {
				line, err := reader.ReadString('\n')
				if err != nil {
					return err
				}
				if strings.HasPrefix(line, "#") {
					continue
				}
				if line != l.line(n, round) {
					return fmt.Errorf("source %d, round %d: unexpected packet %q", n, round, line)
				}
				total++
				break
			}
			if i == 0 && n == 0 {
				l.latencies[round] = time.Duration(time.Now().UnixNano() - l.sent[round].Load())
			}
		}
		if l.halfway != nil && round+1 == len(l.sent)/2 {
			l.halfway <- struct{}{}
		}
	}
	l.deliveries.Add(total)
	return nil
}

func (l *soak) await(t *testing.T, barrier <-chan struct{}) {
	t.Helper()
	timer := time.NewTimer(15 * time.Second)
	defer timer.Stop()
	for range l.conns {
		select {
		case <-barrier:
		case err := <-l.failures:
			t.Fatal(err)
		case <-timer.C:
			t.Fatal("subscribers failed to drain")
		case <-t.Context().Done():
			t.Fatal(t.Context().Err())
		}
	}
}

func (l *soak) restart(t *testing.T, proc *os.Process, leaf interopServer, hub string) soakStatus {
	t.Helper()
	start := time.Now()
	if err := proc.Signal(syscall.SIGUSR2); err != nil {
		t.Fatal(err)
	}
	l.checkTransfer(t, proc, leaf)
	elapsed := time.Since(start)
	leaf.awaitLink(t, hub, "is2")
	leaf.awaitReadiness(t, http.StatusOK)
	status := l.monitor(t, len(l.conns))
	t.Logf("upgrade restored=%d elapsed=%s ready=%s", len(l.conns), elapsed.Round(time.Millisecond), time.Since(start).Round(time.Millisecond))
	return status
}

func (l *soak) checkTransfer(t *testing.T, proc *os.Process, leaf interopServer) {
	t.Helper()
	body := waitForFile(t, filepath.Join(leaf.dir, "liveupgrade.json.old"), json.Valid)
	var ack struct {
		PID, Transferred, Restored int
	}
	if err := json.Unmarshal(body, &ack); err != nil || ack.PID != proc.Pid || ack.Transferred != len(l.conns) || ack.Restored != len(l.conns) {
		t.Fatalf("unexpected restart acknowledgement %q: %v", body, err)
	}
}

func (l *soak) checkLiveUpgrade(t *testing.T, proc *os.Process, leaf interopServer, start time.Time) {
	t.Helper()
	l.checkTransfer(t, proc, leaf)
	info, err := os.Stat(filepath.Join(leaf.dir, "liveupgrade.json.old"))
	if err != nil {
		t.Fatal(err)
	}
	bursts := 0
	for i := range l.sent {
		when := time.Unix(0, l.sent[i].Load())
		if !when.Before(start) && !when.After(info.ModTime()) {
			bursts++
		}
	}
	if bursts == 0 {
		t.Fatal("no bursts overlapped the restart")
	}
	t.Logf("live upgrade restored=%d acknowledgement=%s overlapping_bursts=%d", len(l.conns), info.ModTime().Sub(start).Round(time.Millisecond), bursts)
}

type soakStatus struct {
	Memory struct {
		Heap      uint64 `json:"go_heap_bytes"`
		Positions int    `json:"historydb_cells_used"`
	} `json:"memory"`
	Dupecheck struct {
		Unique int `json:"uniques_out"`
	} `json:"dupecheck"`
	Totals struct {
		Clients int `json:"clients"`
	} `json:"totals"`
	Uplinks []struct {
		Started int64  `json:"t_connect"`
		Address string `json:"addr_loc"`
		Link    string `json:"link"`
	} `json:"uplinks"`
	Alarms []json.RawMessage `json:"alarms"`
}

func (l *soak) monitor(t *testing.T, clients int) soakStatus {
	t.Helper()
	var status soakStatus
	for _, path := range []string{"/readyz", "/status.json"} {
		if err := l.check(t.Context(), path, &status); err != nil {
			t.Fatal(err)
		}
	}
	if status.Totals.Clients != clients || len(status.Uplinks) != 1 || status.Uplinks[0].Link != "is2" || len(status.Alarms) != 0 || status.Memory.Heap == 0 {
		t.Fatalf("unexpected node status: %+v", status)
	}
	l.peakHeap = max(l.peakHeap, status.Memory.Heap)
	return status
}

func (l *soak) check(ctx context.Context, path string, status *soakStatus) error {
	req, err := http.NewRequestWithContext(ctx, "GET", "http://127.0.0.1:14501"+path, nil)
	if err != nil {
		return err
	}
	r, err := l.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer r.Body.Close()
	if r.StatusCode != 200 {
		return errors.New("regional node unavailable")
	}
	if path == "/status.json" {
		return json.NewDecoder(io.LimitReader(r.Body, testStatusLimit)).Decode(status)
	}
	_, err = io.Copy(io.Discard, r.Body)
	return err
}
