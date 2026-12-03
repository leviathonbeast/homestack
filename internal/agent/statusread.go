package agent

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Reading SnapRAID's status without waking a disk. `snapraid status` reads
// the first content file it finds in snapraid.conf, all of it, and only
// looks at the others' size and time. When that's on a data or parity disk
// that has spun down, reading the status spins it up again. So:
//   - it's read as a parity job finishes, while the disks still spin
//     (snapraid-job after a sync or check; the heal job here);
//   - otherwise only when SnapRAID has saved its content file since it was
//     last read (a run by hand), never just because time has passed;
//   - and always with the content files that aren't on a data or parity
//     disk (the boot or cache disk) listed first, when there are any.
// snapraid-job does the same (read_status, status_conf, content_time).

// inFolder says whether path p is inside folder dir ("/mnt/disk1/" or not).
func inFolder(p, dir string) bool {
	dir = strings.TrimRight(dir, "/")
	return dir != "" && strings.HasPrefix(p, dir+"/")
}

// onArray says whether a path is on one of the array's data or parity
// disks, from the path alone: nothing is read.
func (c *snapConf) onArray(p string) bool {
	for _, d := range c.data {
		if inFolder(p, d.Path) {
			return true
		}
	}
	for _, d := range c.parity {
		if inFolder(p, filepath.Dir(d.Path)) {
			return true
		}
	}
	return false
}

// statusContent is the content files in the order to read the status
// from: the ones off the array first, then the rest, each as listed.
func (c *snapConf) statusContent() []string {
	var off, on []string
	for _, p := range c.content {
		if c.onArray(p) {
			on = append(on, p)
		} else {
			off = append(off, p)
		}
	}
	return append(off, on...)
}

// contentTime is when SnapRAID last saved its content file, from the
// copies off the array (every copy is saved together). Even looking at a
// file's time can read its disk, when the system hasn't kept the file's
// details in memory, so the copies on data or parity disks aren't looked
// at: with no other, it's zero, and the status waits for the next parity
// job to be read.
func (c *snapConf) contentTime() time.Time {
	var newest time.Time
	for _, p := range c.content {
		if c.onArray(p) {
			continue
		}
		if fi, err := os.Stat(p); err == nil && fi.ModTime().After(newest) {
			newest = fi.ModTime()
		}
	}
	return newest
}

// statusConf is snapraid.conf with its content files in statusContent's
// order, written to a temporary file for `snapraid status` (or the file
// itself, when the order is already right). done removes the copy.
func (a *Agent) statusConf() (path string, done func()) {
	orig := a.snapraidConf()
	conf, err := readSnapConf(orig)
	if err != nil || slices.Equal(conf.statusContent(), conf.content) {
		return orig, func() {}
	}
	var b strings.Builder
	for line := range strings.SplitSeq(readText(orig), "\n") {
		if f := strings.Fields(line); len(f) > 0 && f[0] == "content" {
			continue
		}
		b.WriteString(line + "\n")
	}
	for _, p := range conf.statusContent() {
		b.WriteString("content " + p + "\n")
	}
	f, err := os.CreateTemp("", "snapraid-status-*.conf")
	if err != nil {
		return orig, func() {}
	}
	name := f.Name()
	_, werr := f.WriteString(b.String())
	if cerr := f.Close(); werr != nil || cerr != nil {
		os.Remove(name)
		return orig, func() {}
	}
	return name, func() { os.Remove(name) }
}

// snapStatus runs `snapraid status` the way that reads the least.
func (a *Agent) snapStatus(ctx context.Context) string {
	c, done := a.statusConf()
	defer done()
	o, _ := a.cmd(ctx, 5*time.Minute, "snapraid", "-c", c, "status")
	return o
}

// saveStatus reads SnapRAID's status now, while a job that has just run
// has the disks spinning, and saves it where the scheduled Parity status
// does, so nothing needs to read it later from a disk that's asleep by
// then. Also its count of blocks with silent errors, which the scheduled
// one alerts on when it changes.
func (a *Agent) saveStatus(ctx context.Context) {
	o := a.snapStatus(ctx)
	s, e := parseSnapStatus(o)
	if len(s) == 0 {
		forgetParityStatus() // couldn't: read it when next asked
		return
	}
	_ = writeFileAtomic(a.statusFile(), []byte(o), 0o640)
	_ = writeFileAtomic(filepath.Join(a.opt.StateDir, "snapraid-status.bad"), []byte(strconv.Itoa(badBlocks(e))+"\n"), 0o640)
	parityCache.Lock()
	parityCache.summary, parityCache.errors, parityCache.at, parityCache.fresh = s, e, time.Now(), false
	parityCache.Unlock()
}
