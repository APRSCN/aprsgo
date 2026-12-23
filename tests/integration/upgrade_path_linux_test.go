//go:build linux

package integration

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// A restart of the old image can restore all sockets and still leave the
// deployment on the wrong release. Check the running inode after activation
func TestUpgradeThroughReleaseSymlink(t *testing.T) {
	dir := t.TempDir()
	port, _ := reserveLocalPorts(t)
	cfg := fmt.Sprintf("ServerId TESTING\nPassCode 31421\nMyAdmin Lab\nMyEmail lab@example.invalid\nRunDir .\nListen Client igate tcp 127.0.0.1 %d\n", port)
	if err := os.WriteFile(filepath.Join(dir, "server.conf"), []byte(cfg), 0600); err != nil {
		t.Fatal(err)
	}
	exe := serverBinary
	current := filepath.Join(dir, "current")
	if err := os.Symlink(exe, current); err != nil {
		t.Fatal(err)
	}
	proc := startTestServer(t, dir, current, "server.conf")
	conn := testDial(t, port)
	input := bufio.NewReader(conn)
	expect := func(prefix string) {
		t.Helper()
		got, err := input.ReadString('\n')
		if err != nil || !strings.HasPrefix(got, prefix) {
			t.Fatalf("expected %q, received %q: %v", prefix, got, err)
		}
	}
	expect("# APRSGo ")
	if _, err := io.WriteString(conn, "user LAB-1 pass -1 vers lab 1 filter b/SRC\r\n"); err != nil {
		t.Fatal(err)
	}
	expect("# logresp LAB-1 unverified")

	next := stagedBinary(t, dir, exe)
	original, err := os.Stat(exe)
	if err != nil {
		t.Fatal(err)
	}
	if replacement, err := os.Stat(next); err != nil || os.SameFile(original, replacement) {
		t.Fatalf("upgrade test needs two distinct executables: %v", err)
	}
	// Switch forward, roll back, then activate the replacement again. A
	// stale acknowledgement must not satisfy a subsequent transition
	for i, target := range []string{next, exe, next} {
		link := filepath.Join(dir, "staged")
		if err = os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
		if err = os.Rename(link, current); err != nil {
			t.Fatal(err)
		}
		if err = proc.Signal(syscall.SIGUSR2); err != nil {
			t.Fatal(err)
		}
		log := waitForFile(t, filepath.Join(dir, "server.log"), func(b []byte) bool {
			return bytes.Contains(b, []byte("live upgrade failed")) || bytes.Count(b, []byte("In-place restart complete")) == i+1
		})
		if bytes.Contains(log, []byte("live upgrade failed")) {
			t.Fatal("could not run the replacement")
		}
		receipt := filepath.Join(dir, "liveupgrade.json.old")
		waitForFile(t, receipt, func(b []byte) bool { return bytes.Contains(b, []byte(`"restored":1`)) })
		if err := os.Rename(receipt, filepath.Join(dir, fmt.Sprintf("receipt-%d", i))); err != nil {
			t.Fatal(err)
		}
		running, err := os.Stat(fmt.Sprintf("/proc/%d/exe", proc.Pid))
		if err != nil {
			t.Fatal(err)
		}
		want, err := os.Stat(target)
		if err != nil || !os.SameFile(running, want) {
			t.Fatalf("restart succeeded but the new release is not running: %v", err)
		}
		if _, err = io.WriteString(conn, "#filter?\r\n"); err != nil {
			t.Fatal(err)
		}
		expect("# filters: b/SRC")
	}
}

// In containers with a noexec /tmp, the test runner mounts a second copy
// read-only outside the writable work directory
func stagedBinary(t *testing.T, dir, exe string) string {
	t.Helper()
	if path := os.Getenv("APRSGO_TEST_UPGRADE_BIN"); path != "" {
		if !filepath.IsAbs(path) {
			t.Fatal("use an absolute path to the second test executable")
		}
		return path
	}
	source, err := os.Open(exe)
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	next := filepath.Join(dir, "next")
	out, err := os.OpenFile(next, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0700)
	if err != nil {
		t.Fatal(err)
	}
	_, err = io.Copy(out, source)
	if err = errors.Join(err, out.Close()); err != nil {
		t.Fatal(err)
	}
	return next
}
