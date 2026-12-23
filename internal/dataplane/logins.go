package dataplane

import (
	"strings"
	"sync"
)

// LoginRegistry supplies the Q loop check with verified local connection names.
type LoginRegistry struct {
	mu       sync.RWMutex
	sessions map[uint64]string
	counts   map[string]int
}

// Logins tracks verified downstream names across all listeners.
var Logins = &LoginRegistry{sessions: make(map[uint64]string), counts: make(map[string]int)}

// Add registers a verified call, replacing any prior call for the session.
func (r *LoginRegistry) Add(session uint64, call string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.remove(session)
	call = strings.ToUpper(call)
	r.sessions[session] = call
	r.counts[call]++
}

// Remove forgets the session without affecting other users of its callsign.
func (r *LoginRegistry) Remove(session uint64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.remove(session)
}

func (r *LoginRegistry) remove(session uint64) {
	if call, ok := r.sessions[session]; ok {
		delete(r.sessions, session)
		r.counts[call]--
		if r.counts[call] == 0 {
			delete(r.counts, call)
		}
	}
}

// Contains reports whether a verified session owns this call, ignoring case.
func (r *LoginRegistry) Contains(call string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.counts[strings.ToUpper(call)] > 0
}
