//go:build unix

package integration

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strconv"
	"syscall"
	"testing"
	"time"
)

var serverBinary string

// Run the same entry point as the installed server. The isolated Linux runner
// supplies the packaged executable, so it needs neither Go nor a source tree.
func TestMain(m *testing.M) {
	serverBinary = os.Getenv("APRSGO_TEST_SERVER_BIN")
	if serverBinary != "" {
		if !filepath.IsAbs(serverBinary) {
			fmt.Fprintln(os.Stderr, "APRSGO_TEST_SERVER_BIN must be absolute")
			os.Exit(1)
		}
		os.Exit(m.Run())
	}
	dir, err := os.MkdirTemp("", "aprsgo-integration-*")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	serverBinary = filepath.Join(dir, "aprsgo")
	args := []string{"build", "-o", serverBinary}
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, setting := range info.Settings {
			if setting.Key == "-race" && setting.Value == "true" {
				args = append(args, "-race")
			}
		}
	}
	cmd := exec.Command("go", append(args, ".")...)
	cmd.Dir = "../.."
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	code := 1
	if err := cmd.Run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
	} else {
		code = m.Run()
	}
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

func reserveLocalPorts(t *testing.T) (int, int) {
	t.Helper()
	port := func() *net.TCPListener {
		l, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	a := port()
	defer a.Close()
	b := port()
	defer b.Close()
	return a.Addr().(*net.TCPAddr).Port, b.Addr().(*net.TCPAddr).Port
}

func waitForFile(t *testing.T, path string, match func([]byte) bool) []byte {
	t.Helper()
	deadline := time.Now().Add(12 * time.Second)
	for {
		data, err := os.ReadFile(path)
		if err == nil && match(data) {
			return data
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s: %v", filepath.Base(path), err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func startTestServer(t *testing.T, dir, exe, configFile string, extra ...string) *os.Process {
	t.Helper()
	args := append([]string{"-c", configFile, "-p", "server.pid", "-o", "stderr", "-e", "info"}, extra...)
	requiresUser := configFile == "server.conf" || slices.Contains(extra, "-tier2")
	if requiresUser && (os.Getuid() == 0 || os.Geteuid() == 0) {
		t.Skip("run directive-mode service tests as an unprivileged user")
	}
	logfile := filepath.Join(dir, "server.log")
	out, err := os.Create(logfile)
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	// Go cancels t.Context before cleanup. Keep the subprocess alive until
	// cleanup can send SIGTERM and verify the graceful shutdown path
	deadline, ok := t.Deadline()
	if !ok {
		deadline = time.Now().Add(time.Minute)
	}
	ctx, cancel := context.WithDeadline(context.WithoutCancel(t.Context()), deadline)
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Dir = dir
	cmd.Stdout, cmd.Stderr = out, out
	if err := cmd.Start(); err != nil {
		cancel()
		t.Fatal(err)
	}
	finished := make(chan error, 1)
	go func() { finished <- cmd.Wait() }()
	t.Cleanup(func() {
		defer cancel()
		_ = cmd.Process.Signal(syscall.SIGTERM)
		select {
		case err := <-finished:
			if err != nil {
				t.Errorf("server shutdown: %v", err)
			}
		case <-time.After(8 * time.Second):
			_ = cmd.Process.Kill()
			<-finished
			t.Error("server did not shut down")
		}
		if t.Failed() {
			log, _ := os.ReadFile(logfile)
			t.Logf("end of server log: %s", log[max(0, len(log)-8192):])
		}
	})
	waitForFile(t, logfile, func(b []byte) bool { return bytes.Contains(b, []byte("Accept thread ready.")) })
	return cmd.Process
}

func testDial(t *testing.T, port int) net.Conn {
	t.Helper()
	conn, err := net.DialTimeout("tcp4", "127.0.0.1:"+strconv.Itoa(port), 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if err = conn.SetDeadline(time.Now().Add(40 * time.Second)); err != nil {
		t.Fatal(err)
	}
	return conn
}
