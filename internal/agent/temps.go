package agent

import (
	"encoding/json"
	"net/http"
	"os"
	"slices"
	"sync"
	"time"
)

// Each disk's temperature over the last day, a reading every 5 minutes,
// for the disk cards and a disk's page. It's what the disk poller read
// anyway (smartctl -n standby), so it never wakes a disk: a sleeping disk
// has no reading, and its line has a gap. Kept by serial number (sdc can
// be another disk after a restart) and saved in the state folder, so a
// restart doesn't lose the day.

const (
	tempEvery = 5 * time.Minute
	tempKeep  = 24 * time.Hour
)

// TempPoint is one reading.
type TempPoint struct {
	T int64 `json:"t"` // unix seconds
	V int   `json:"v"` // °C
}

type tempHistory struct {
	mu     sync.Mutex
	path   string
	loaded bool
	disks  map[string][]TempPoint
	saved  time.Time
}

// tempKey names a disk in the history: its serial, else its name.
func tempKey(d Disk) string {
	if d.Serial != "" {
		return d.Serial
	}
	return "/dev/" + d.Name
}

func (h *tempHistory) load() {
	if h.loaded {
		return
	}
	h.loaded = true
	h.disks = map[string][]TempPoint{}
	if b, err := os.ReadFile(h.path); err == nil {
		_ = json.Unmarshal(b, &h.disks)
	}
}

// observe keeps a reading of each awake disk, at most one every 5 minutes,
// and forgets readings older than a day.
func (h *tempHistory) observe(disks []Disk, now time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.load()
	cut := now.Add(-tempKeep).Unix()
	for _, d := range disks {
		if d.Temp == nil || d.Asleep {
			continue
		}
		k := tempKey(d)
		pts := h.disks[k]
		if n := len(pts); n > 0 && now.Unix()-pts[n-1].T < int64(tempEvery/time.Second)-30 {
			continue
		}
		h.disks[k] = append(pts, TempPoint{T: now.Unix(), V: *d.Temp})
	}
	for k, pts := range h.disks {
		i := 0
		for i < len(pts) && pts[i].T < cut {
			i++
		}
		if i == len(pts) {
			delete(h.disks, k)
		} else {
			h.disks[k] = pts[i:]
		}
	}
	if now.Sub(h.saved) >= 10*time.Minute {
		h.saved = now
		if b, err := json.Marshal(h.disks); err == nil {
			_ = writeFileAtomic(h.path, b, 0o640)
		}
	}
}

func (h *tempHistory) snapshot() map[string][]TempPoint {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.load()
	out := make(map[string][]TempPoint, len(h.disks))
	for k, pts := range h.disks {
		out[k] = slices.Clone(pts)
	}
	return out
}

// DiskHistoryView is GET /v1/disks/history: each disk's last day of
// temperatures and last week of spin-ups (wakes.go), by its name now.
type DiskHistoryView struct {
	Every int                    `json:"every"` // seconds between temperature readings
	Temps map[string][]TempPoint `json:"temps"` // sdc → readings
	Wakes map[string][]Wake      `json:"wakes"` // sdc → spin-ups
}

func (a *Agent) getDiskHistory(w http.ResponseWriter, r *http.Request) {
	temps, wakes := a.temps.snapshot(), a.wakes.snapshot()
	v := DiskHistoryView{Every: int(tempEvery / time.Second), Temps: map[string][]TempPoint{}, Wakes: map[string][]Wake{}}
	for _, d := range a.disks.snapshot() {
		if pts, ok := temps[tempKey(d)]; ok {
			v.Temps[d.Name] = pts
		}
		if ws, ok := wakes[tempKey(d)]; ok {
			v.Wakes[d.Name] = ws
		}
	}
	writeJSON(w, 200, v)
}
