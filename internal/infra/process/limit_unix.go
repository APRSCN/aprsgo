//go:build unix

package process

import (
	"fmt"

	"golang.org/x/sys/unix"
)

// CheckFileLimit verifies the requested limit without changing the process
func CheckFileLimit(minimum int) error {
	_, err := prepareFileLimit(minimum)
	return err
}

// EnsureFileLimit raises the soft file descriptor limit if required
func EnsureFileLimit(minimum int) error {
	next, err := prepareFileLimit(minimum)
	if err != nil || next == nil {
		return err
	}
	return unix.Setrlimit(unix.RLIMIT_NOFILE, next)
}

func prepareFileLimit(minimum int) (*unix.Rlimit, error) {
	if minimum == 0 {
		return nil, nil
	}
	var current unix.Rlimit
	if err := unix.Getrlimit(unix.RLIMIT_NOFILE, &current); err != nil {
		return nil, fmt.Errorf("read file descriptor limits: %w", err)
	}
	return planFileLimit(current, minimum)
}

// Plan against a copy so the deployment check cannot alter process limits.
// Never lower the current limit or attempt to raise the hard ceiling
func planFileLimit(current unix.Rlimit, minimum int) (*unix.Rlimit, error) {
	if uint64(current.Cur) >= uint64(minimum) {
		return nil, nil
	}
	if uint64(current.Max) < uint64(minimum) {
		return nil, fmt.Errorf("FileLimit %d exceeds the hard limit of %d", minimum, current.Max)
	}
	if err := setSoftLimit(&current.Cur, minimum); err != nil {
		return nil, err
	}
	return &current, nil
}

// Rlimit uses signed fields on FreeBSD and unsigned fields on Linux and macOS
func setSoftLimit[T ~uint64 | ~int64 | ~uint32 | ~int32](limit *T, minimum int) error {
	value := T(minimum)
	if minimum < 0 || value < 0 || uint64(value) != uint64(minimum) {
		return fmt.Errorf("file limit outside the platform range")
	}
	*limit = value
	return nil
}
