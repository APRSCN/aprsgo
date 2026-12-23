package dataplane

import "github.com/APRSCN/aprsgo/internal/pkg/historydb"

// History holds the admission and filter state of a paused bus.
type History struct {
	Duplicates []historydb.DupeKey `json:"duplicates,omitempty"`
	IGates     []historydb.Station `json:"igates,omitempty"`
}

// Snapshot returns learned IGates and optionally the current duplicate
// window after PauseDispatch.
func (b *Bus) Snapshot(keepDuplicates bool) History {
	h := History{IGates: b.igates.Snapshot()}
	if keepDuplicates {
		h.Duplicates = b.dupes.Snapshot()
	}
	return h
}

// Restore seeds a new bus before packet admission is activated.
func (b *Bus) Restore(h History) {
	b.dupes.Restore(h.Duplicates)
	b.igates.Restore(h.IGates)
}
