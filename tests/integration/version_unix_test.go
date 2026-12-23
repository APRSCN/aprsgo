//go:build unix

package integration

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Compare independent client-visible surfaces on the same built executable
func TestServerVersion(t *testing.T) {
	out, err := exec.CommandContext(t.Context(), serverBinary, "-v").Output()
	if err != nil {
		t.Fatal(err)
	}
	banner := strings.TrimSpace(string(out))
	version, codename, ok := strings.Cut(strings.TrimPrefix(banner, "APRSGo "), "/")
	if !ok || !strings.HasPrefix(banner, "APRSGo ") || version == "" || codename == "" {
		t.Fatalf("unexpected version banner %q", banner)
	}

	dir := t.TempDir()
	port, status := reserveLocalPorts(t)
	cfg := fmt.Sprintf(`server:
  id: TESTING
  listeners:
    - {mode: client, protocol: tcp, host: 127.0.0.1, port: %d}
  http_status:
    - {host: 127.0.0.1, port: %d}
`, port, status)
	if err := os.WriteFile(filepath.Join(dir, "server.yaml"), []byte(cfg), 0600); err != nil {
		t.Fatal(err)
	}
	startTestServer(t, dir, serverBinary, "server.yaml")
	line, err := bufio.NewReader(testDial(t, port)).ReadString('\n')
	if err != nil || strings.TrimSpace(line) != "# "+banner {
		t.Fatalf("client greeting %q does not match %q: %v", line, banner, err)
	}

	client := &http.Client{Timeout: 5 * time.Second}
	defer client.CloseIdleConnections()
	baseURL := fmt.Sprintf("http://127.0.0.1:%d", status)
	response, err := client.Get(baseURL + "/status.json")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var doc struct {
		Server struct {
			Software string `json:"software"`
			Version  string `json:"software_version"`
		} `json:"server"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&doc); err != nil {
		t.Fatal(err)
	}
	if doc.Server.Software != "APRSGo" || doc.Server.Version != version {
		t.Fatalf("status software %q version %q does not match %q", doc.Server.Software, doc.Server.Version, banner)
	}

	// The working directory contains no UI files. Only the embedded dashboard
	// can serve the index after an explicit configuration was selected.
	index, err := client.Get(baseURL + "/")
	if err != nil {
		t.Fatal(err)
	}
	defer index.Body.Close()
	if index.StatusCode != http.StatusOK || !strings.HasPrefix(index.Header.Get("Content-Type"), "text/html") {
		t.Fatalf("embedded dashboard returned %s (%s)", index.Status, index.Header.Get("Content-Type"))
	}
}
