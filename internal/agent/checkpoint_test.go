package agent

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// Each replacement asks before its point of no return, and the name to type
// is the slot's. Adding a disk has none: Cancel undoes it.
func TestCheckpointPlacement(t *testing.T) {
	cases := map[string]string{"copy": "detach", "rebuild": "remove-old", "replace-parity": "swap", "rebuild-parity": "place"}
	for method, key := range cases {
		op := &ReplaceOp{Method: method, Pool: "disk3", OldSerial: "OLD1", FSType: "ext4"}
		if method == "copy" || method == "rebuild" {
			op.Steps = stepsFor(method, op.Pool, true)
		} else {
			op.Pool = "parity 1"
			op.Steps = assignSteps(op)
		}
		addCheckpoint(op)
		n := 0
		for _, s := range op.Steps {
			if s.Checkpoint == nil {
				continue
			}
			n++
			if s.Key != key || s.Checkpoint.Type != op.Pool || s.Checkpoint.Title == "" || s.Checkpoint.Text == "" {
				t.Errorf("%s: checkpoint on %q, %+v", method, s.Key, s.Checkpoint)
			}
		}
		if n != 1 {
			t.Errorf("%s: %d checkpoints", method, n)
		}
	}
	for _, method := range []string{"add-data", "add-parity"} {
		op := &ReplaceOp{Method: method, Pool: "disk6", FSType: "ext4"}
		op.Steps = assignSteps(op)
		addCheckpoint(op)
		for _, s := range op.Steps {
			if s.Checkpoint != nil {
				t.Errorf("%s has a checkpoint on %s", method, s.Key)
			}
		}
	}
	// A copy releases the old disk in a step of its own, after the copy.
	keys := []string{}
	for _, s := range stepsFor("copy", "disk2", true) {
		keys = append(keys, s.Key)
	}
	if strings.Join(keys, " ") != "hold wipe replace resilver detach expand release" {
		t.Errorf("copy steps: %v", keys)
	}
}

// The job stops at the checkpoint, and only the slot's name gets past it.
func TestJobWaitsAtCheckpoint(t *testing.T) {
	dir := t.TempDir()
	a := New(Options{StateDir: dir, LogDir: dir, LockFile: filepath.Join(dir, "lock"), Runner: &scriptRunner{out: map[string]string{}}})
	op := &ReplaceOp{ID: "j1", Method: "copy", Pool: "disk2", OldSerial: "OLD1", State: "running", Started: time.Now()}
	op.Steps = stepsFor("copy", "disk2", true)
	addCheckpoint(op)
	for i := range 4 { // hold, wipe, replace, resilver
		op.Steps[i].State = "done"
	}
	a.saveOp(op)
	if err := a.runReplace(context.Background(), func(string) {}); err != nil {
		t.Fatalf("stopping at a checkpoint isn't a failure: %v", err)
	}
	got := a.loadOp()
	if got.State != "confirm" || got.Steps[4].State != "pending" || got.Steps[4].Confirmed != nil || !strings.Contains(got.Message, "Release the old disk") {
		t.Fatalf("not waiting: %s %q %+v", got.State, got.Message, got.Steps[4])
	}
	if v := a.replaceView(context.Background()); v.Cancel == nil || !v.Cancel.OK || !strings.Contains(v.Cancel.Text, "carries on on its old disk") {
		t.Errorf("cancel at the checkpoint: %+v", v.Cancel)
	}

	ctx := context.Background()
	if err := a.replaceContinue(ctx, false, ""); err == nil || !strings.Contains(err.Error(), "confirm") {
		t.Errorf("Continue must not skip the checkpoint: %v", err)
	}
	if err := a.replaceConfirm(ctx, "disk3"); err == nil || !strings.Contains(err.Error(), "Type disk2") {
		t.Errorf("the wrong name must be refused: %v", err)
	}
	if a.loadOp().Steps[4].Confirmed != nil {
		t.Fatal("confirmed by the wrong name")
	}
	if err := a.replaceConfirm(ctx, " disk2 "); err != nil {
		t.Fatalf("confirm: %v", err)
	}
	for end := time.Now().Add(5 * time.Second); a.jobs.runningAction() != "" && time.Now().Before(end); {
		time.Sleep(20 * time.Millisecond)
	}
	got = a.loadOp()
	if got.Steps[4].Confirmed == nil || got.State == "confirm" {
		t.Errorf("not past the checkpoint: %s %+v", got.State, got.Steps[4])
	}
}

// Cancelling at a copy's checkpoint drops the new disk; the old one stays.
func TestCancelAtCopyCheckpoint(t *testing.T) {
	r := &scriptRunner{out: map[string]string{"zpool detach disk2 /dev/disk/by-id/ata-NEW": ""}}
	a := New(Options{StateDir: t.TempDir(), Runner: r})
	op := &ReplaceOp{Method: "copy", Pool: "disk2", NewDevice: "/dev/disk/by-id/ata-NEW", OldVdev: "/dev/disk/by-id/ata-OLD-part1", State: "confirm"}
	op.Steps = stepsFor("copy", "disk2", true)
	addCheckpoint(op)
	for i := range 4 {
		op.Steps[i].State = "done"
	}
	a.saveOp(op)
	if err := a.replaceCancel(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(r.ran, "\n"), "zpool detach disk2 /dev/disk/by-id/ata-NEW") {
		t.Errorf("the new disk wasn't detached: %v", r.ran)
	}
	if got := a.loadOp(); got.State != "cancelled" || !strings.Contains(got.Message, "carries on on its old disk") {
		t.Errorf("after cancel: %s %q", got.State, got.Message)
	}
}

func TestCancelInfo(t *testing.T) {
	done := func(op *ReplaceOp, keys ...string) *ReplaceOp {
		for i := range op.Steps {
			for _, k := range keys {
				if op.Steps[i].Key == k {
					op.Steps[i].State = "done"
				}
			}
		}
		return op
	}
	rebuild := &ReplaceOp{Method: "rebuild", Pool: "disk3", State: "paused", Steps: stepsFor("rebuild", "disk3", true)}
	if c := cancelInfo(rebuild); !c.OK {
		t.Errorf("rebuild before create: %+v", c)
	}
	if c := cancelInfo(done(rebuild, "hold", "remove-old", "wipe", "create")); c.OK || !strings.Contains(c.Text, "Can't be cancelled") {
		t.Errorf("rebuild after create: %+v", c)
	}
	par := &ReplaceOp{Method: "rebuild-parity", Pool: "parity 1", State: "paused", FSType: "ext4"}
	par.Steps = assignSteps(par)
	if c := cancelInfo(done(par, "hold", "wipe", "format", "place")); c.OK {
		t.Errorf("rebuild-parity after place: %+v", c)
	}
	mv := &ReplaceOp{Method: "replace-parity", Pool: "parity 1", State: "confirm", FSType: "ext4"}
	mv.Steps = assignSteps(mv)
	if c := cancelInfo(done(mv, "hold", "wipe", "format", "copy")); !c.OK || !strings.Contains(c.Text, "stays on its old disk") {
		t.Errorf("replace-parity before the swap: %+v", c)
	}
	if cancelInfo(&ReplaceOp{State: "done"}) != nil {
		t.Error("a finished job has nothing to cancel")
	}
}

// A copy is finished when a resilver ends after it started: an older one in
// the pool's scan line doesn't count.
func TestResilverEnded(t *testing.T) {
	started := time.Date(2026, 11, 20, 9, 0, 0, 0, time.Local)
	if ok, n := resilverEnded("resilvered 1.23T in 05:01:02 with 0 errors on Fri Nov 20 14:01:02 2026", started); !ok || n != 0 {
		t.Errorf("finished: %v %d", ok, n)
	}
	if ok, n := resilverEnded("resilvered 1.23T in 05:01:02 with 3 errors on Fri Nov 20 14:01:02 2026", started); !ok || n != 3 {
		t.Errorf("with errors: %v %d", ok, n)
	}
	if ok, _ := resilverEnded("resilvered 900G in 04:00:00 with 0 errors on Sun Oct  4 03:10:01 2026", started); ok {
		t.Error("a resilver from before the copy counts")
	}
	if ok, _ := resilverEnded("scrub repaired 0B in 10:22:03 with 0 errors on Sun Oct 11 03:10:01 2026", started); ok {
		t.Error("a scrub isn't a resilver")
	}
	if ok, _ := resilverEnded("resilvered 1.23T in 05:01:02 with 0 errors on Sun Oct  4 03:10:01 2026", time.Time{}); !ok {
		t.Error("a job from before checkpoints has no start time: any resilver counts")
	}
}

// zpool status from a real attach and detach (OpenZFS on Debian 13, file
// disks shown as by-id paths): the copy is finished and clean while both
// disks are in, and the old one is gone after the release.
func TestCopyWithRealZpoolStatus(t *testing.T) {
	const old, new = "/dev/disk/by-id/ata-OLD_DISK-part1", "/dev/disk/by-id/ata-NEW_DISK-part1"
	status := func(devices string) string {
		return "  pool: disk3\n state: ONLINE\n  scan: resilvered 101M in 00:00:00 with 0 errors on Fri Nov 27 00:31:04 2026\nconfig:\n\n" +
			"        NAME           STATE     READ WRITE CKSUM\n        disk3          ONLINE       0     0     0\n" + devices +
			"\nerrors: No known data errors\n"
	}
	mirrored := status("          mirror-0     ONLINE       0     0     0\n            " + old + "  ONLINE       0     0     0\n            " + new + "  ONLINE       0     0     0\n")
	r := &scriptRunner{out: map[string]string{
		"zpool list -Hp -o name,size,alloc,free,frag,cap,health": "disk3\t12000000000000\t8000000000000\t4000000000000\t3%\t66%\tONLINE\n",
		"zpool status -P disk3":                                  mirrored,
	}}
	a := New(Options{StateDir: t.TempDir(), Runner: r})
	ctx := context.Background()
	attached := time.Date(2026, 11, 27, 0, 31, 3, 0, time.Local)
	op := &ReplaceOp{Method: "copy", Pool: "disk3", OldVdev: old, NewDevice: new, Copying: attached, Steps: stepsFor("copy", "disk3", true)}

	p, err := a.poolByName(ctx, "disk3")
	if err != nil || !slices.Equal(p.Devices, []string{old, new}) || !a.oldStillIn(p, op) {
		t.Fatalf("mirrored: %v %v", err, p)
	}
	if d, err := a.stepResilver(ctx, op, func(string) {}); err != nil || !strings.Contains(d, "on both disks now") {
		t.Fatalf("resilver: %q %v", d, err)
	}
	// A resilver that ended before this copy started is an older one.
	early := *op
	early.Copying = attached.Add(2 * time.Hour)
	if done, _ := resilverEnded(p.Scan, early.Copying); done {
		t.Error("an older resilver counts as this copy")
	}

	r.out["zpool status -P disk3"] = status("          " + new + "  ONLINE       0     0     0\n")
	p, _ = a.poolByName(ctx, "disk3")
	if a.oldStillIn(p, op) {
		t.Error("the old disk still counts after the release")
	}
}
