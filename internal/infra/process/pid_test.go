package process

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestPIDOwnership(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "aprsgo.pid")
	cleanup, err := WritePID(path, false)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	if _, err := WritePID(path, false); err == nil {
		t.Fatal("accepted duplicate owner")
	}
	if runtime.GOOS == "windows" {
		return // Windows exclusively opens new PID files
	}
	if err := os.Rename(path, path+".old"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path + ".old")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	cleanup()
	if _, err := os.Stat(path); err != nil {
		t.Fatal("cleanup deleted a successor's PID file")
	}
}
