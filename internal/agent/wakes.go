package agent

import (
	"encoding/json"
	"os"
	"slices"
	"sync"
	"time"
)

// Spin-ups: each time a disk the poller last saw asleep is awake again,
// with what held the array then (the mover, a parity job), kept for a
// week. Each start wears a hard disk's motor and heads a little, so the
// disk cards show how often it happens, and why when it's known. The
// poller looks once a minute, and a disk spun down stays down for the
// spin-down delay (15 minutes at least), so none are missed.

const wakeKeep = 7 * 24 * time.Hour

// Wake is one spin-up.
type Wake struct {
	T  int64  `json:"t"`            // unix seconds (the poller's minute)
	By string `json:"by,omitempty"` // the storage task running then, if any
}

type wakeLog struct {
	mu     sync.Mutex
	path   string
	loaded bool
	disks  map[string][]Wake // by tempKey
	saved  time.Time
	dirty  bool
}

func (w *wakeLog) load() {
	if w.loaded {
		return
	}
	w.loaded = true
	w.disks = map[string][]Wake{}
	if b, err := os.ReadFile(w.path); err == nil {
		_ = json.Unmarshal(b, &w.disks)
	}
}

// observe compares the poller's last look with this one. A disk counts as
// woken only when SMART was read normally now (not a failed read that
// merely didn't say "asleep").
func (w *wakeLog) observe(prev, now []Disk, by func() string, at time.Time) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.load()
	was := map[string]bool{}
	for _, d := range prev {
		was[tempKey(d)] = d.Asleep
	}
	for _, d := range now {
		k := tempKey(d)
		if asleep, seen := was[k]; seen && asleep && !d.Asleep && d.Health != "unknown" {
			w.disks[k] = append(w.disks[k], Wake{T: at.Unix(), By: by()})
			w.dirty = true
		}
	}
	cut := at.Add(-wakeKeep).Unix()
	for k, ws := range w.disks {
		i := 0
		for i < len(ws) && ws[i].T < cut {
			i++
		}
		if i == len(ws) {
			delete(w.disks, k)
		} else if i > 0 {
			w.disks[k] = ws[i:]
		}
	}
	if w.dirty && at.Sub(w.saved) >= 10*time.Minute {
		w.saved, w.dirty = at, false
		if b, err := json.Marshal(w.disks); err == nil {
			_ = writeFileAtomic(w.path, b, 0o640)
		}
	}
}

// since counts a disk's spin-ups after t.
func (w *wakeLog) since(d Disk, t time.Time) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.load()
	n := 0
	for _, x := range w.disks[tempKey(d)] {
		if x.T >= t.Unix() {
			n++
		}
	}
	return n
}

func (w *wakeLog) snapshot() map[string][]Wake {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.load()
	out := make(map[string][]Wake, len(w.disks))
	for k, ws := range w.disks {
		out[k] = slices.Clone(ws)
	}
	return out
}
