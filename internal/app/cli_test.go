package app

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/APRSCN/aprsgo/internal/infra/config"
)

func TestEnvironmentOptions(t *testing.T) {
	t.Setenv("APRSGO_CONFIG", filepath.Join("..", "..", "deploy", "docker.yaml"))
	t.Setenv("APRSGO_NO_IS2", "true")
	t.Setenv("APRSGO_TIER2", "0")
	t.Setenv("APRSGO_LOG_OUTPUT", "stderr")
	t.Setenv("APRSGO_SERVER_ID", "MYNODE")
	o, err := parseOptions([]string{"-o", "stdout"}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	c, _, err := o.source.Read()
	if err != nil || !c.NoIS2 || c.Tier2 || c.Server.ID != "MYNODE" || c.Log.Output != "stdout" {
		t.Fatalf("unexpected environment options: %v", err)
	}
	if len(c.Server.HTTPStatus) != 1 || len(c.Server.HTTPUpload) != 0 || c.Server.Status != (config.Endpoint{}) || len(c.Server.Uplinks) != 0 {
		t.Fatal("container defaults must isolate uploads and upstream traffic")
	}
	t.Setenv("APRSGO_TIER2", "true")
	if err := Run([]string{"-y"}, nil); !errors.Is(err, config.ErrTier2Profile) {
		t.Fatalf("regional profile check bypassed: %v", err)
	}
	t.Setenv("APRSGO_NO_IS2", "bad")
	if _, err := parseOptions(nil, io.Discard); !errors.Is(err, config.ErrEnvironment) {
		t.Fatalf("invalid protocol option: %v", err)
	}
	o, err = parseOptions([]string{"-c", "config.yaml", "-no-is2=false", "-tier2=false"}, io.Discard)
	if err != nil || o.source.NoIS2 || o.source.Tier2 || o.source.Path != "config.yaml" {
		t.Fatalf("explicit flags did not take precedence: %v", err)
	}
}

func TestDirectiveServiceOptions(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join("..", "..", "deploy", "tier2.example.conf")
	args := []string{"-n", "radio-2", "-c", src, "-e", "info", "-o", "file", "-r", dir, "-u", "operator", "-t", "/opt/aprsgo", "-f"}
	opts, err := parseOptions(args, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	cfg, _, err := opts.source.Read()
	if err != nil || cfg.Log.File != filepath.Join(dir, "radio-2.log") {
		t.Fatalf("wrong log target %q: %v", cfg.Log.File, err)
	}
	for _, bad := range []string{"..", "/tmp/run", "a/b", "name\n", "-"} {
		if _, err := parseOptions([]string{"-n", bad}, io.Discard); err == nil {
			t.Errorf("accepted instance name %q", bad)
		}
	}
	if err := Run([]string{"-y", "-c", src, "-o", "syslog"}, nil); (err != nil) != (runtime.GOOS == "windows") {
		t.Fatalf("unexpected syslog check result: %v", err)
	}
	if err := Run([]string{"-c", src, "-p", filepath.Join(dir, "service.pid"), "-f", "-tier2", "-y"}, nil); !errors.Is(err, config.ErrTier2Profile) {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("check wrote files: %v %v", entries, err)
	}
}

func TestServiceUserRequirement(t *testing.T) {
	for _, test := range []struct {
		args      []string
		wantsUser bool
	}{
		{[]string{"-c", "node.conf"}, true},
		{[]string{"-f", "-c", "etc/server"}, true},
		{[]string{"-c", "user.YAML"}, false},
		{[]string{"-tier2", "-c", "node.json"}, true},
		{[]string{"-tier2"}, true},
		{[]string{"-tier2", "-u", "radio"}, false},
		{[]string{"-tier2", "-c", "node.conf", "-y"}, false},
	} {
		o, err := parseOptions(test.args, io.Discard)
		if err != nil || o.requiresServiceUser() != test.wantsUser {
			t.Fatalf("unexpected account policy for %v: %v", test.args, err)
		}
	}
	if os.Geteuid() == 0 {
		if err := Run([]string{"-c", "missing.conf"}, nil); !errors.Is(err, errRootService) {
			t.Fatalf("started with elevated privileges: %v", err)
		}
	}
}
