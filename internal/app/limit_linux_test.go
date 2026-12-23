//go:build linux

package app

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/APRSCN/aprsutils"
	"golang.org/x/sys/unix"
)

// Exercise the deployment command against the real host without changing
// limits or starting listeners. Only the requested FileLimit varies
func TestRegionalPreflightRejectsImpossibleFileLimit(t *testing.T) {
	var lim unix.Rlimit
	if err := unix.Getrlimit(unix.RLIMIT_NOFILE, &lim); err != nil {
		t.Fatal(err)
	}
	if lim.Max >= math.MaxInt32 {
		t.Skip("all supported FileLimit values fit within this hard limit")
	}
	path := filepath.Join(t.TempDir(), "test.conf")
	const example = `ServerId LABT2
PassCode %d
MyAdmin Lab
MyEmail station@radio.internal
RunDir .
FileLimit %d
Listen Client igate tcp 0.0.0.0 14580
HTTPStatus 127.0.0.1 14501
Uplink Hub full tcp hub.radio.internal 10152
`
	for _, requested := range []uint64{lim.Max, lim.Max + 1} {
		data := fmt.Sprintf(example, aprsutils.Passcode("LABT2"), requested)
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		err := Run([]string{"-y", "-tier2", "-c", path}, nil)
		if requested == lim.Max {
			if err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), fmt.Sprintf("hard limit of %d", lim.Max)) {
			t.Fatalf("preflight accepted FileLimit %d or gave an unrelated error: %v", requested, err)
		}
	}
}
