package agent

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// With P parity levels, up to P disks can be down at once (data and parity
// together) and a data disk still be rebuilt. Checked against SnapRAID 15.1
// with dual parity: two data disks, or a data disk and a parity disk, gone.
func TestRebuildWithParityLevels(t *testing.T) {
	levels := func(mounted ...bool) ParityStatus {
		ps := ParityStatus{Configured: true, Synced: true}
		for i, m := range mounted {
			ps.Parity = append(ps.Parity, ParityDisk{Name: parityName(i + 1), Mounted: m})
		}
		return ps
	}
	ok := func(n int) ArraySlot {
		return ArraySlot{Snap: fmt.Sprintf("d%d", n), Pool: fmt.Sprintf("disk%d", n), State: "ONLINE", Mounted: true}
	}
	gone := func(n int) ArraySlot {
		return ArraySlot{Snap: fmt.Sprintf("d%d", n), Pool: fmt.Sprintf("disk%d", n), State: "MISSING"}
	}
	this := gone(3)
	cases := []struct {
		name   string
		all    []ArraySlot
		ps     ParityStatus
		method string // "" = refused
		why    string
	}{
		{"1 parity, the rest working", []ArraySlot{ok(1), ok(2), this, ok(4), ok(5)}, levels(true), "rebuild", "as of the last parity sync"},
		{"1 parity, another data disk down", []ArraySlot{ok(1), gone(2), this, ok(4), ok(5)}, levels(true), "", "disk2 is down too. With 1 parity disk, up to 1 disk"},
		{"1 parity, it's down", []ArraySlot{ok(1), ok(2), this, ok(4), ok(5)}, levels(false), "", "No parity disk is mounted"},
		{"2 parity, another data disk down", []ArraySlot{ok(1), gone(2), this, ok(4), ok(5)}, levels(true, true), "rebuild", "disk2 is down too, but 2 parity disks can rebuild up to 2 disks at once"},
		{"2 parity, parity 2 down", []ArraySlot{ok(1), ok(2), this, ok(4), ok(5)}, levels(true, false), "rebuild", "parity 2 is down too"},
		{"2 parity, both down", []ArraySlot{ok(1), ok(2), this, ok(4), ok(5)}, levels(false, false), "", "No parity disk is mounted"},
		{"2 parity, two more data disks down", []ArraySlot{ok(1), gone(2), this, gone(4), ok(5)}, levels(true, true), "", "this would make 3"},
		{"2 parity, parity 1 and a data disk down", []ArraySlot{ok(1), gone(2), this, ok(4), ok(5)}, levels(false, true), "", "parity 1 and disk2 are down too"},
		{"3 parity, two more data disks down", []ArraySlot{ok(1), gone(2), this, gone(4), ok(5)}, levels(true, true, true), "rebuild", "disk2 and disk4 are down too, but 3 parity disks"},
		{"3 parity, three more down", []ArraySlot{ok(1), gone(2), this, gone(4), gone(5)}, levels(true, true, true), "", "up to 3 disks"},
	}
	for _, c := range cases {
		m, why := methodFor(this, c.all, c.ps)
		if m != c.method || !strings.Contains(why, c.why) {
			t.Errorf("%s: %q %q", c.name, m, why)
		}
	}
}

// A job's parity sync never runs while another disk is down (it would
// record what's missing as deleted): it's skipped, saying why, and the job
// still finishes, so the mover and the parity jobs come back on.
func TestSyncWaitsForEveryDisk(t *testing.T) {
	dir := t.TempDir()
	conf := filepath.Join(dir, "snapraid.conf")
	os.WriteFile(conf, []byte("parity /mnt/parity1/snapraid.parity\n2-parity /mnt/parity2/snapraid.2-parity\ncontent /var/snapraid.content\ndata d1 /mnt/disk1/\ndata d2 /mnt/disk2/\n"), 0o644)
	t.Setenv("HOMESTACK_SNAPRAID_CONF", conf)
	a := New(Options{StateDir: dir, LogDir: dir, Runner: &scriptRunner{out: map[string]string{}}})
	a.setHold("test")
	op := &ReplaceOp{Method: "rebuild", Pool: "disk2", State: "running", Steps: []ReplaceStep{
		{Key: "sync", Title: "Update parity", State: "pending"},
		{Key: "release", Title: "Resume the mover and parity jobs", State: "pending"},
	}}
	a.saveOp(op)
	if err := a.runReplace(context.Background(), func(string) {}); err != nil {
		t.Fatal(err)
	}
	got := a.loadOp()
	if got.State != "done" || got.Steps[0].State != "skipped" || !strings.Contains(got.Steps[0].Detail, "still down") {
		t.Fatalf("sync: %s %+v", got.State, got.Steps[0])
	}
	if !strings.Contains(got.Message, "Parity isn't updated yet") || a.hold() != "" {
		t.Errorf("done message %q, hold %q", got.Message, a.hold())
	}
}

// A new parity level needs one content file more than the levels, each on
// its own disk: SnapRAID's first sync of it refuses otherwise.
func TestNewParityLevelNeedsContentFiles(t *testing.T) {
	a, _, _ := assignHost(t)
	p := a.planAssign(context.Background(), false)
	s := p.view.NextParity
	if s == nil || !strings.Contains(s.Blocked, "at least 3 content files") || !strings.Contains(s.Blocked, "/mnt/disk2/snapraid.content") {
		t.Fatalf("next parity: %+v", s)
	}
}
