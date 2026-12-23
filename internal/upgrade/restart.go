package upgrade

import (
	"context"
	"os"
)

// Feed contains the single upstream socket of a regional node and its
// private protocol state. It is independent of inbound session counts.
type Feed struct {
	File  *os.File
	State []byte
}

// Sessions carries the descriptors and the listener-owned state for an
// in-place restart. Only the process performing the handoff can supply it
type Sessions struct {
	Files []*os.File
	State []byte
	Feed  *Feed
}

// Close releases descriptors not adopted by the recipient
func (s *Sessions) Close() {
	for _, f := range s.Files {
		_ = f.Close()
	}
	s.Files = nil
	if s.Feed != nil {
		_ = s.Feed.File.Close()
		s.Feed = nil
	}
}

// TakeSessions returns the collection once, before local services start
func TakeSessions() *Sessions {
	s := incomingSessions
	incomingSessions = nil
	return s
}

var incomingSessions *Sessions

// Restart replaces the current executable with the same PID. On any return
// the caller still owns the running services and must resume paused sessions
func Restart(ctx context.Context, executable, runDir string, s Sessions) error {
	return restart(ctx, executable, runDir, s)
}
