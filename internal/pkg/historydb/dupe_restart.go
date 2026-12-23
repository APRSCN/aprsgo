package historydb

import "time"

// DupeKey stores the bytes of one canonical or altered packet key. APRS
// information fields need not be UTF-8, including during JSON handoff.
type DupeKey struct {
	Key []byte `json:"key"`
	At  int64  `json:"at"`
}

// Snapshot returns all unexpired keys, including corruption variants, in
// expiry order. No packet history needs to be replayed after an upgrade.
func (d *DupeChecker) Snapshot() []DupeKey {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.pruneLocked(d.now())
	out := make([]DupeKey, 0, len(d.seen))
	for e := d.order.Front(); e != nil; e = e.Next() {
		v := e.Value.(*dupeEntry)
		out = append(out, DupeKey{Key: []byte(v.key), At: v.at.UnixNano()})
	}
	return out
}

// Restore imports keys into a fresh cache without extending their lifetime.
// Prefer the newest entries if the cache limit has been reduced.
func (d *DupeChecker) Restore(keys []DupeKey) {
	d.mu.Lock()
	defer d.mu.Unlock()
	now := d.now()
	newer := now
	if first := d.order.Front(); first != nil {
		newer = first.Value.(*dupeEntry).at
	}
	for i := len(keys) - 1; i >= 0 && len(d.seen) < d.capacity; i-- {
		v := keys[i]
		at := time.Unix(0, v.At)
		if len(v.Key) == 0 || at.After(newer) || now.Sub(at) >= d.window || d.seen[string(v.Key)] != nil {
			continue
		}
		key := string(v.Key)
		d.seen[key] = d.order.PushFront(&dupeEntry{key, at})
		newer = at
	}
}
