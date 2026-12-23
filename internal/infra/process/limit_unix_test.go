//go:build unix

package process

import (
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func TestFileLimitPlanIsReadOnly(t *testing.T) {
	current := unix.Rlimit{Cur: 512, Max: 1024}
	for _, minimum := range []int{0, 256, 512} {
		if next, err := planFileLimit(current, minimum); err != nil || next != nil {
			t.Fatalf("unnecessary update for %d: %+v %v", minimum, next, err)
		}
	}
	next, err := planFileLimit(current, 1024)
	if err != nil || next == nil || next.Cur != 1024 || next.Max != 1024 || current.Cur != 512 {
		t.Fatalf("invalid limit plan: %+v %v", next, err)
	}
	if next, err := planFileLimit(current, 10000); next != nil || err == nil ||
		!strings.Contains(err.Error(), "10000") || !strings.Contains(err.Error(), "1024") {
		t.Fatalf("impossible upgrade passed preflight: %+v %v", next, err)
	}
}

func TestFileLimitCheckLeavesProcessLimitsAlone(t *testing.T) {
	var before, after unix.Rlimit
	if err := unix.Getrlimit(unix.RLIMIT_NOFILE, &before); err != nil {
		t.Fatal(err)
	}
	minimum := 1
	if before.Cur > 0 && before.Cur < before.Max && uint64(before.Cur) < uint64(^uint(0)>>1) {
		minimum = int(before.Cur) + 1
	}
	if err := CheckFileLimit(minimum); err != nil {
		t.Fatal(err)
	}
	if err := unix.Getrlimit(unix.RLIMIT_NOFILE, &after); err != nil || before != after {
		t.Fatalf("preflight changed the process limit from %+v to %+v: %v", before, after, err)
	}
}
