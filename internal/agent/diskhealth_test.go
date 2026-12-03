package agent

import (
	"context"
	"math"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// A disk's page: smartctl's exit status as SnapRAID's flags, and
// SnapRAID's estimate from the attributes (ataSMART: 8 reallocated).
func TestSMARTDetailFlagsAndEstimate(t *testing.T) {
	r := &scriptRunner{out: map[string]string{"smartctl -n standby -x -j /dev/sde": ataSMART}}
	dir := t.TempDir()
	a := New(Options{StateDir: dir, LogDir: dir, Runner: r})
	v, err := a.smartDetail(context.Background(), Disk{Name: "sde", Rotational: true}, false)
	if err != nil {
		t.Fatal(err)
	}
	if f := v.Flags; f == nil || !f.ErrorLogged || f.Failing || f.PreFail || f.PreFailLogged || f.SelfTestError {
		t.Errorf("exit status 64 is the error log: %+v", v.Flags)
	}
	if v.FailRate == nil || math.Abs(*v.FailRate-1.58288) > 1e-4 || v.FailBy != 5 || math.Abs(*v.FailProb-failChance(*v.FailRate)) > 1e-12 {
		t.Errorf("estimate %v %v by %d, SnapRAID 1.58288 by 5", v.FailRate, v.FailProb, v.FailBy)
	}
}

// The poller works out the estimate from what it reads anyway, and keeps
// it while the disk sleeps.
func TestPollerEstimate(t *testing.T) {
	healthy := `{"smart_status": {"passed": true}, "temperature": {"current": 31},
	  "ata_smart_attributes": {"table": [
	    {"id": 5, "name": "Reallocated_Sector_Ct", "value": 100, "raw": {"value": 0, "string": "0"}},
	    {"id": 197, "name": "Current_Pending_Sector", "value": 100, "raw": {"value": 0, "string": "0"}},
	    {"id": 198, "name": "Offline_Uncorrectable", "value": 100, "raw": {"value": 0, "string": "0"}}]}}`
	r := &scriptRunner{out: map[string]string{"smartctl -n standby -H -A -j -l devstat /dev/sdb": healthy}}
	dir := t.TempDir()
	a := New(Options{StateDir: dir, LogDir: dir, Runner: r})
	d := Disk{Name: "sdb", Model: "WDC WD80EFAX-68KNBN0", Rotational: true}
	a.disks.smart(context.Background(), &d)
	// A WD disk without 187: 198's healthy rate, the "4%" SnapRAID shows.
	if d.FailProb == nil || math.Round(*d.FailProb*100) != 4 || d.FailBy != 0 {
		t.Errorf("%v by %d", d.FailProb, d.FailBy)
	}
	ssd := Disk{Name: "sdb", Model: "Samsung SSD 870"}
	a.disks.smart(context.Background(), &ssd)
	if ssd.FailProb != nil {
		t.Error("an SSD has no estimate")
	}
}

func TestTempHistory(t *testing.T) {
	h := &tempHistory{path: filepath.Join(t.TempDir(), "t.json")}
	t0 := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	temp := func(v int) *int { return &v }
	for i := range 20 { // a reading a minute: one kept every 5
		h.observe([]Disk{{Name: "sdb", Serial: "S1", Temp: temp(30 + i%3)}, {Name: "sdc", Serial: "S2", Asleep: true}}, t0.Add(time.Duration(i)*time.Minute))
	}
	got := h.snapshot()
	if len(got["S1"]) != 4 || got["S2"] != nil {
		t.Fatalf("%v", got)
	}
	// A day later the old readings are gone, and the disk with none left too.
	h.observe(nil, t0.Add(25*time.Hour))
	if len(h.snapshot()) != 0 {
		t.Errorf("%v", h.snapshot())
	}
	// Saved, and read back after a restart.
	h.observe([]Disk{{Name: "sdb", Serial: "S1", Temp: temp(33)}}, t0.Add(26*time.Hour))
	again := &tempHistory{path: h.path}
	if pts := again.snapshot()["S1"]; len(pts) != 1 || pts[0].V != 33 {
		t.Errorf("%v", pts)
	}
}

func TestWakeLog(t *testing.T) {
	w := &wakeLog{path: filepath.Join(t.TempDir(), "w.json")}
	t0 := time.Date(2026, 12, 3, 3, 0, 0, 0, time.UTC)
	by := func(s string) func() string { return func() string { return s } }
	asleep := []Disk{{Name: "sdb", Serial: "S1", Asleep: true, Health: "ok"}, {Name: "sdc", Serial: "S2", Asleep: true, Health: "ok"}}
	// sdb woken by the mover; sdc's SMART read failed, which isn't a wake.
	w.observe(asleep, []Disk{{Name: "sdb", Serial: "S1", Health: "ok"}, {Name: "sdc", Serial: "S2", Health: "unknown"}}, by("Mover"), t0)
	// Awake to awake, and a disk seen for the first time: no wake.
	w.observe([]Disk{{Name: "sdb", Serial: "S1", Health: "ok"}}, []Disk{{Name: "sdb", Serial: "S1", Health: "ok"}, {Name: "sdd", Serial: "S3", Health: "ok"}}, by(""), t0.Add(time.Minute))
	w.observe(asleep, []Disk{{Name: "sdb", Serial: "S1", Health: "ok"}}, by(""), t0.Add(2*time.Hour))
	got := w.snapshot()
	if len(got["S1"]) != 2 || got["S1"][0].By != "Mover" || got["S1"][1].By != "" || got["S2"] != nil || got["S3"] != nil {
		t.Fatalf("%v", got)
	}
	if n := w.since(Disk{Serial: "S1"}, t0.Add(time.Hour)); n != 1 {
		t.Errorf("since: %d", n)
	}
	// A week on, forgotten.
	w.observe(nil, nil, by(""), t0.Add(8*24*time.Hour))
	if len(w.snapshot()) != 0 {
		t.Errorf("%v", w.snapshot())
	}
}

// Spin up all: a block read from each sleeping SATA hard disk, past its
// cache. Spin down all: the spinning ones, never while a task uses them.
func TestSpinAll(t *testing.T) {
	r := &scriptRunner{out: map[string]string{
		"which hdparm":       "/usr/sbin/hdparm\n",
		"hdparm -C /dev/sdb": "drive state is:  standby\n",
		"hdparm -C /dev/sdc": "drive state is:  active/idle\n",
		"hdparm -y /dev/sdc": "issuing standby command\n",
		"dd if=/dev/sdb":     "",
	}}
	dir := t.TempDir()
	a := New(Options{StateDir: dir, LogDir: dir, Runner: r, LockFile: filepath.Join(dir, "lock")})
	a.disks.disks = []Disk{
		{Name: "sda", Role: "system", Rotational: true, Transport: "sata"},
		{Name: "sdb", Role: "disk1", Rotational: true, Transport: "sata", Size: 8e12},
		{Name: "sdc", Role: "disk2", Rotational: true, Transport: "sata"},
		{Name: "nvme0n1", Role: "cache", Transport: "nvme"},
	}
	if err := a.spinAll(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	var dd []string
	for _, l := range r.ran {
		if strings.HasPrefix(l, "dd ") {
			dd = append(dd, l)
		}
	}
	if len(dd) != 1 || !strings.Contains(dd[0], "if=/dev/sdb") || !strings.Contains(dd[0], "iflag=direct") || slices.ContainsFunc(r.ran, func(l string) bool { return strings.Contains(l, "sda") }) {
		t.Fatalf("spin up: %v", r.ran)
	}
	r.ran = nil
	if err := a.spinAll(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(r.ran, "hdparm -y /dev/sdc") || slices.Contains(r.ran, "hdparm -y /dev/sdb") {
		t.Errorf("spin down: %v", r.ran)
	}

	f, _ := a.jobs.tryLock()
	defer unlock(f)
	if err := a.spinAll(context.Background(), false); err == nil || !strings.Contains(err.Error(), "Busy") {
		t.Errorf("spun down while a task uses the disks: %v", err)
	}
}

// Nightly jobs further apart than the spin-down delay are pointed out,
// with how to run them back to back.
func TestWearWarnings(t *testing.T) {
	mover := nightJob{id: "mover", title: "Mover", s: Schedule{Enabled: true, Every: "daily", Hour: 3}, took: 12 * time.Minute}
	sync := nightJob{id: "parity-sync", title: "Parity sync", s: Schedule{Enabled: true, Every: "daily", Hour: 4, Minute: 30}, waits: true}
	backup := nightJob{id: "backup", title: "Backup", s: Schedule{Enabled: true, Every: "daily", Hour: 2, Minute: 15}, took: 2 * time.Minute}
	w := wearWarnings([]nightJob{sync, mover, backup}, 30*time.Minute)
	if len(w) != 2 {
		t.Fatalf("%q", w)
	}
	if w[0] != "Backup (done by 02:17 last time) and Mover (03:00) are 43 minutes apart. The disks sleep after 30 idle minutes, so they spin down in between and up again: an extra start for each disk. Run them back to back: start Mover soon after Backup is done, e.g. at 02:22." {
		t.Errorf("%s", w[0])
	}
	if !strings.Contains(w[1], "Mover (done by 03:12 last time) and Parity sync (04:30) are 78 minutes apart") || !strings.Contains(w[1], "a few minutes after Mover, e.g. at 03:05. It waits for Mover to finish.") {
		t.Errorf("%s", w[1])
	}
	// Close enough, or disks never spun down: nothing to say.
	sync.s.Hour, sync.s.Minute = 3, 5
	if w := wearWarnings([]nightJob{mover, sync}, 30*time.Minute); len(w) != 0 {
		t.Errorf("%q", w)
	}
	if w := wearWarnings([]nightJob{backup, mover}, 0); len(w) != 0 {
		t.Errorf("%q", w)
	}
	// Across midnight: 23:30 then 00:40 is 70 minutes.
	late := nightJob{title: "Mover", s: Schedule{Every: "daily", Hour: 23, Minute: 30}}
	early := nightJob{title: "Parity sync", s: Schedule{Every: "daily", Minute: 40}, waits: true}
	if w := wearWarnings([]nightJob{early, late}, 30*time.Minute); len(w) != 1 || !strings.Contains(w[0], "70 minutes") {
		t.Errorf("%q", w)
	}
}

// Split parity: two disks, one level. Every disk's rate counts; the level
// is what protects.
func TestSlotsRisk(t *testing.T) {
	r := 0.04745
	disks := []Disk{{Name: "sda", FailRate: &r}, {Name: "sdb", FailRate: &r}, {Name: "sdc", FailRate: &r}}
	parity := []ParitySlot{{Label: "Parity 1", Level: 1, DevName: "sda"}, {Label: "Parity 1 (2)", Level: 1, DevName: "sdb"}}
	data := []ArraySlot{{Pool: "disk1", DevName: "sdc"}, {Pool: "disk2"}}
	got := slotsRisk(parity, data, disks)
	if got.Parity != 1 || got.Disks != 3 || !slices.Equal(got.Unknown, []string{"Disk 2"}) || math.Abs(got.AnyFail-failChance(3*r)) > 1e-12 {
		t.Errorf("%+v", got)
	}
}
