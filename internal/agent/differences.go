package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"homestack/internal/notify"
)

// The Differences and Recovery pages: what's changed on the data disks
// since the last sync (snapraid diff), bringing back files that were
// removed (snapraid -m fix), and healing the silent errors scrubs found
// (snapraid -e fix, then a scrub of the bad blocks). Checked against
// SnapRAID 15.2.

// ---------- Differences ----------

// DiffEntry is one changed file.
type DiffEntry struct {
	Kind     string `json:"kind"` // added, removed, updated, moved, copied, relocated, restored
	Disk     string `json:"disk"`
	Path     string `json:"path"`               // relative to the disk
	FromDisk string `json:"fromDisk,omitempty"` // moved, copied, relocated: where it was
	FromPath string `json:"fromPath,omitempty"`
}

// SnapRAID's log names for them (scan.c).
var diffKinds = map[string]string{"add": "added", "remove": "removed", "update": "updated", "move": "moved", "copy": "copied", "relocate": "relocated", "restore": "restored"}

// diffKeep is how many changed files are kept to list; the totals are
// always complete.
const diffKeep = 100000

// DiffResult is one diff: its totals, and its changed files.
type DiffResult struct {
	Taken     time.Time
	By        string // check (Check now) or sync (the parity sync's own)
	Counts    map[string]int
	Entries   []DiffEntry
	Truncated bool
}

// unescapeTag undoes SnapRAID's escaping of a log field (esc_tag in
// support.c): \n, \r, \d for ':' and \\ for '\'.
func unescapeTag(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
			switch s[i] {
			case 'n':
				b.WriteByte('\n')
			case 'r':
				b.WriteByte('\r')
			case 'd':
				b.WriteByte(':')
			default:
				b.WriteByte(s[i])
			}
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// parseDiffLog reads what snapraid -l writes for a diff: a scan: line per
// changed file, and summary:<kind>:<count> totals at the end. A ':' in a
// name is escaped, so splitting on ':' is safe.
func parseDiffLog(r io.Reader) (*DiffResult, error) {
	res := &DiffResult{Counts: map[string]int{}}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	for sc.Scan() {
		line := sc.Text()
		switch {
		case strings.HasPrefix(line, "scan:"):
			f := strings.Split(line, ":")
			kind, ok := diffKinds[f[1]]
			if !ok || len(f) < 4 {
				continue // equal, or not a file line
			}
			e := DiffEntry{Kind: kind}
			switch f[1] {
			case "move": // scan:move:<disk>:<from>:<to>
				if len(f) < 5 {
					continue
				}
				e.Disk, e.FromDisk, e.FromPath, e.Path = f[2], f[2], unescapeTag(f[3]), unescapeTag(f[4])
			case "copy", "relocate": // scan:copy:<disk>:<from>:<disk>:<to>
				if len(f) < 6 {
					continue
				}
				e.FromDisk, e.FromPath, e.Disk, e.Path = f[2], unescapeTag(f[3]), f[4], unescapeTag(f[5])
			default: // scan:add:<disk>:<path> (an update has ": size time -> size time" after it)
				e.Disk, e.Path = f[2], unescapeTag(f[3])
			}
			if len(res.Entries) < diffKeep {
				res.Entries = append(res.Entries, e)
			} else {
				res.Truncated = true
			}
		case strings.HasPrefix(line, "summary:"):
			if f := strings.Split(line, ":"); len(f) == 3 {
				if n, err := strconv.Atoi(f[2]); err == nil {
					res.Counts[f[1]] = n
				}
			}
		}
	}
	return res, sc.Err()
}

// diffStore keeps the newest diff, read again whenever its log changes:
// Check now writes it, and so does the parity sync's own diff
// (snapraid-job), so the page shows what a sync was about to do.
type diffStore struct {
	mu    sync.Mutex
	mtime time.Time
	res   *DiffResult
}

func (a *Agent) diffLog() string { return filepath.Join(a.opt.LogDir, "snapraid-diff.log") }

func (a *Agent) latestDiff() *DiffResult {
	p := a.diffLog()
	fi, err := os.Stat(p)
	if err != nil {
		return nil
	}
	a.diffs.mu.Lock()
	defer a.diffs.mu.Unlock()
	if fi.ModTime().Equal(a.diffs.mtime) {
		return a.diffs.res
	}
	f, err := os.Open(p)
	if err != nil {
		return a.diffs.res
	}
	defer f.Close()
	res, err := parseDiffLog(f)
	if _, done := res.Counts["equal"]; err != nil || !done {
		return a.diffs.res // still being written (a diff is running): the last whole one
	}
	res.Taken, res.By = fi.ModTime(), strings.TrimSpace(readText(p+".by"))
	a.diffs.res, a.diffs.mtime = res, fi.ModTime()
	return res
}

// lastSync is when parity was last brought up to date (nil: never).
func (a *Agent) lastSync() *time.Time {
	if r := a.jobs.lastOK("parity-sync"); r != nil {
		t := r.Finished
		return &t
	}
	return nil
}

// currentDiff is the newest diff when it's from after the last sync: its
// changes aren't in parity yet.
func (a *Agent) currentDiff() *DiffResult {
	d := a.latestDiff()
	if d == nil {
		return nil
	}
	if s := a.lastSync(); s != nil && !d.Taken.After(*s) {
		return nil
	}
	return d
}

// DiffView is what the Differences page shows: the totals, and a page of
// the changed files that match its filters.
type DiffView struct {
	Taken     *time.Time     `json:"taken,omitempty"`
	By        string         `json:"by,omitempty"`
	LastSync  *time.Time     `json:"lastSync,omitempty"`
	Current   bool           `json:"current"` // after the last sync: not in parity yet
	Counts    map[string]int `json:"counts"`
	Disks     []string       `json:"disks"` // the disks with changes, for the filter
	Total     int            `json:"total"` // changed files matching the filters
	Offset    int            `json:"offset"`
	Entries   []DiffEntry    `json:"entries"`
	Listed    int            `json:"listed"`    // changed files listed in all (at most diffKeep)
	Truncated bool           `json:"truncated"` // more changed than are listed
	Running   bool           `json:"running"`   // a check is running
	Why       string         `json:"why,omitempty"`
	Recover   string         `json:"recover,omitempty"` // why removed files can't be brought back now
}

func (a *Agent) diffView(ctx context.Context, q url.Values) DiffView {
	v := DiffView{Counts: map[string]int{}, Disks: []string{}, Entries: []DiffEntry{}, LastSync: a.lastSync()}
	v.Running = a.jobs.runningAction() == "parity-diff"
	if !v.Running {
		if err := a.notBusy(ctx); err != nil {
			v.Why = err.Error()
		}
	}
	v.Recover = a.recoveryBlocked(ctx)
	d := a.latestDiff()
	if d == nil {
		return v
	}
	t := d.Taken
	v.Taken, v.By, v.Counts, v.Listed, v.Truncated = &t, d.By, d.Counts, len(d.Entries), d.Truncated
	v.Current = v.LastSync == nil || d.Taken.After(*v.LastSync)
	if !v.Current {
		return v // a sync has put these into parity since
	}
	kind, disk, find := q.Get("kind"), q.Get("disk"), strings.ToLower(strings.TrimSpace(q.Get("q")))
	seen := map[string]bool{}
	var match []DiffEntry
	for _, e := range d.Entries {
		for _, n := range []string{e.Disk, e.FromDisk} {
			if n != "" && !seen[n] {
				seen[n] = true
				v.Disks = append(v.Disks, n)
			}
		}
		if (kind == "" || e.Kind == kind) && (disk == "" || e.Disk == disk || e.FromDisk == disk) &&
			(find == "" || strings.Contains(strings.ToLower(e.Path), find) || strings.Contains(strings.ToLower(e.FromPath), find)) {
			match = append(match, e)
		}
	}
	sort.Strings(v.Disks)
	v.Total = len(match)
	off, _ := strconv.Atoi(q.Get("offset"))
	limit, _ := strconv.Atoi(q.Get("limit"))
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	off = max(0, min(off, len(match)))
	v.Offset, v.Entries = off, match[off:min(len(match), off+limit)]
	return v
}

// diffCheck runs snapraid diff now (Check now). It reads every data
// disk's folders, so it wakes the disks that are asleep.
func (a *Agent) diffCheck(ctx context.Context) error {
	if err := a.notBusy(ctx); err != nil {
		return err
	}
	if _, err := readSnapConf(a.snapraidConf()); err != nil {
		return refuse("SnapRAID isn't set up (%s is missing).", a.snapraidConf())
	}
	_, err := a.jobs.runFunc("parity-diff", "Checking for differences", func(ctx context.Context, log func(string)) error {
		_ = os.WriteFile(a.diffLog()+".by", []byte("check\n"), 0o644)
		out := filepath.Join(a.opt.LogDir, "snapraid-diff-output.log")
		rc, err := a.runSnapraid(ctx, out, "-l", a.diffLog(), "diff")
		if err != nil {
			return err
		}
		if a.jobs.stopWanted() {
			return errStopped
		}
		if rc != 0 && rc != 2 { // 2: there are differences
			return fmt.Errorf("snapraid diff exited with code %d: %s", rc, lastLines(out, 3))
		}
		d := a.latestDiff()
		if d == nil {
			return errors.New("snapraid diff didn't write its totals")
		}
		n := 0
		for _, k := range diffKindOrder {
			n += d.Counts[k]
		}
		detail := "No differences since the last sync."
		if n > 0 {
			detail = fmt.Sprintf("%d change%s since the last sync: %s.", n, plural(n), diffSummary(d.Counts))
		}
		log(detail)
		a.jobs.setProgress(func(j *Job) { j.Detail = detail })
		return nil
	})
	return err
}

var diffKindOrder = []string{"added", "removed", "updated", "moved", "copied", "relocated", "restored"}

// diffSummary is "3 added, 1 removed" (the kinds there are).
func diffSummary(c map[string]int) string {
	var parts []string
	for _, k := range diffKindOrder {
		if c[k] > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", c[k], k))
		}
	}
	return strings.Join(parts, ", ")
}

// ---------- Recovery ----------

// RecoveryFile is one file an undelete or a heal dealt with.
type RecoveryFile struct {
	Time   time.Time `json:"time"`
	How    string    `json:"how"`    // undelete, heal
	Status string    `json:"status"` // recovered, unrecoverable
	Disk   string    `json:"disk"`
	Path   string    `json:"path"`
}

const recoveryKeep = 5000

func (a *Agent) recoveryFile() string { return filepath.Join(a.opt.StateDir, "recovery.json") }

func (a *Agent) loadRecovery() []RecoveryFile {
	var out []RecoveryFile
	if b, err := os.ReadFile(a.recoveryFile()); err == nil {
		_ = json.Unmarshal(b, &out)
	}
	return out
}

// addRecovery records what a run did, newest first.
func (a *Agent) addRecovery(files []RecoveryFile) {
	a.recMu.Lock()
	defer a.recMu.Unlock()
	all := append(slices.Clone(files), a.loadRecovery()...)
	if len(all) > recoveryKeep {
		all = all[:recoveryKeep]
	}
	if b, err := json.Marshal(all); err == nil {
		_ = writeFileAtomic(a.recoveryFile(), b, 0o640)
	}
}

// parseFixLog reads the status:recovered and status:unrecoverable lines
// snapraid -l writes for a fix (check.c), and whether it got to the end.
func parseFixLog(r io.Reader) (files []RecoveryFile, finished bool) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "summary:exit:") {
			finished = true
		}
		f := strings.SplitN(line, ":", 4)
		if len(f) == 4 && f[0] == "status" && (f[1] == "recovered" || f[1] == "unrecoverable") {
			files = append(files, RecoveryFile{Status: f[1], Disk: f[2], Path: unescapeTag(f[3])})
		}
	}
	return files, finished
}

// snapFilter is an exact path for snapraid -f: anchored at the disk's
// root, with the characters its patterns use escaped. (Unescaped, "Film
// [1080p].mkv" matched "Film 1.mkv" in SnapRAID 15.2.)
func snapFilter(p string) string {
	var b strings.Builder
	b.WriteByte('/')
	for _, r := range p {
		switch r {
		case '\\', '*', '?', '[', ']':
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

// matchPattern says whether a removed file matches a line from the
// Recovery page:
//
//	*.mp4           a name, anywhere
//	Media/Films/    everything in that folder (at any depth below it)
//	Films/*.mkv     a path, or the end of one from a folder on
//	/Media/a.mkv    a leading / anchors it at the disk's root
//
// * and ? don't reach across a /. An invalid pattern matches nothing.
func matchPattern(pat, p string) bool {
	pat = strings.TrimSpace(pat)
	anchored := strings.HasPrefix(pat, "/")
	pat = strings.TrimPrefix(pat, "/")
	if pat == "" {
		return false
	}
	starts := []string{p}
	if !anchored {
		for i := range len(p) {
			if p[i] == '/' {
				starts = append(starts, p[i+1:])
			}
		}
	}
	switch {
	case strings.HasSuffix(pat, "/"): // a folder: its segments, then anything
		segs := strings.Split(strings.TrimSuffix(pat, "/"), "/")
		for _, s := range starts {
			ps := strings.Split(s, "/")
			if len(ps) <= len(segs) {
				continue
			}
			all := true
			for i, g := range segs {
				if ok, err := path.Match(g, ps[i]); err != nil || !ok {
					all = false
					break
				}
			}
			if all {
				return true
			}
		}
		return false
	case !strings.Contains(pat, "/") && !anchored:
		ok, _ := path.Match(pat, path.Base(p))
		return ok
	}
	for _, s := range starts {
		if ok, _ := path.Match(pat, s); ok {
			return true
		}
	}
	return false
}

// recoveryBlocked says why an undelete or a heal can't run now ("" when
// they can): both need every disk, and no other storage task running.
func (a *Agent) recoveryBlocked(ctx context.Context) string {
	if err := a.notBusy(ctx); err != nil {
		return err.Error()
	}
	if op := a.opNow(); op.active() {
		return opTitle(op) + " is in progress. Finish it first."
	}
	conf, err := readSnapConf(a.snapraidConf())
	if err != nil {
		return "SnapRAID isn't set up."
	}
	for _, d := range conf.data {
		if !a.isMounted(ctx, strings.TrimRight(d.Path, "/")) {
			return fmt.Sprintf("%s (%s) isn't mounted. Bringing files back and healing need every disk.", d.Name, d.Path)
		}
	}
	for _, p := range conf.parity {
		if !a.isMounted(ctx, parentMount(p.Path)) {
			return fmt.Sprintf("%s isn't mounted. Bringing files back and healing need every parity disk.", parityLabel(p.Name))
		}
	}
	return ""
}

var reBadBlocks = regexp.MustCompile(`there are (\d+) errors`)

// badBlocks is how many blocks scrubs found silent errors in, from
// snapraid status ("DANGER! In the array there are 3 errors!").
func badBlocks(errs string) int {
	if m := reBadBlocks.FindStringSubmatch(errs); m != nil {
		return atoi(m[1])
	}
	return 0
}

// RecoveryView is what the Recovery page shows.
type RecoveryView struct {
	Bad         int            `json:"bad"` // blocks with silent errors
	StatusAt    *time.Time     `json:"statusAt,omitempty"`
	LastSync    *time.Time     `json:"lastSync,omitempty"`
	Fixed       int            `json:"fixed"` // since the last sync
	Lost        int            `json:"lost"`
	Files       []RecoveryFile `json:"files"` // since the last sync, newest first
	DiffTaken   *time.Time     `json:"diffTaken,omitempty"`
	DiffCurrent bool           `json:"diffCurrent"`
	Removed     int            `json:"removed"` // in the current diff
	Running     *Job           `json:"running,omitempty"`
	Why         string         `json:"why,omitempty"` // why undelete and heal can't run now
}

func (a *Agent) recoveryView(ctx context.Context) RecoveryView {
	v := RecoveryView{Files: []RecoveryFile{}, LastSync: a.lastSync()}
	ps := a.parityStatus(ctx)
	v.Bad, v.StatusAt = badBlocks(ps.Errors), ps.Checked
	for _, f := range a.loadRecovery() {
		if v.LastSync != nil && !f.Time.After(*v.LastSync) {
			break // newest first: the rest are from before the last sync
		}
		v.Files = append(v.Files, f)
		if f.Status == "recovered" {
			v.Fixed++
		} else {
			v.Lost++
		}
	}
	if d := a.latestDiff(); d != nil {
		t := d.Taken
		v.DiffTaken = &t
		v.DiffCurrent = v.LastSync == nil || d.Taken.After(*v.LastSync)
		v.Removed = d.Counts["removed"]
	}
	if _, running := a.jobs.snapshot(); running != nil && (running.Action == "parity-undelete" || running.Action == "parity-heal") {
		v.Running = running
	}
	if v.Running == nil {
		v.Why = a.recoveryBlocked(ctx)
	}
	return v
}

// removedNow are the current diff's removed files (an undelete brings
// back only these).
func (a *Agent) removedNow() ([]DiffEntry, error) {
	d := a.currentDiff()
	if d == nil {
		return nil, refuse("There's no list of what's changed since the last sync. Check for differences first (the Differences page).")
	}
	var out []DiffEntry
	for _, e := range d.Entries {
		if e.Kind == "removed" {
			out = append(out, e)
		}
	}
	return out, nil
}

// undeletePreview is what the patterns would bring back.
func (a *Agent) undeletePreview(patterns []string) ([]DiffEntry, error) {
	removed, err := a.removedNow()
	if err != nil {
		return nil, err
	}
	var pats []string
	for _, p := range patterns {
		if p = strings.TrimSpace(p); p != "" {
			if _, err := path.Match(strings.Trim(p, "/"), ""); err != nil {
				return nil, refuse("%q isn't a pattern Homestack can read.", p)
			}
			pats = append(pats, p)
		}
	}
	if len(pats) == 0 {
		return nil, refuse("Give at least one name, path or pattern.")
	}
	out := []DiffEntry{}
	for _, e := range removed {
		if slices.ContainsFunc(pats, func(p string) bool { return matchPattern(p, e.Path) }) {
			out = append(out, e)
		}
	}
	return out, nil
}

// undelete brings removed files back from parity, as they were at the
// last sync. -m restores only files that are missing, so nothing that's
// there is ever overwritten; each file is named exactly (escaped, on its
// own disk), so nothing else comes back with it.
func (a *Agent) undelete(ctx context.Context, files []DiffEntry) error {
	if why := a.recoveryBlocked(ctx); why != "" {
		return refuse("%s", why)
	}
	removed, err := a.removedNow()
	if err != nil {
		return err
	}
	known := map[string]bool{}
	for _, e := range removed {
		known[e.Disk+"\x00"+e.Path] = true
	}
	groups := map[string][]string{}
	n := 0
	for _, f := range files {
		if !known[f.Disk+"\x00"+f.Path] {
			return refuse("%s on %s isn't among the files removed since the last sync. Check for differences again.", f.Path, f.Disk)
		}
		if !slices.Contains(groups[f.Disk], f.Path) {
			groups[f.Disk] = append(groups[f.Disk], f.Path)
			n++
		}
	}
	if n == 0 {
		return refuse("Pick at least one file.")
	}
	conf, err := readSnapConf(a.snapraidConf())
	if err != nil {
		return refuse("SnapRAID isn't set up.")
	}
	roots := map[string]string{}
	for _, d := range conf.data {
		roots[d.Name] = a.sys(strings.TrimRight(d.Path, "/"))
	}
	disks := slices.Sorted(maps.Keys(groups))
	title := fmt.Sprintf("Bringing back %d file%s", n, plural(n))
	_, err = a.jobs.runFunc("parity-undelete", title, func(ctx context.Context, log func(string)) error {
		now := time.Now()
		var results []RecoveryFile
		defer func() { a.addRecovery(results) }()
		out := filepath.Join(a.opt.LogDir, "snapraid-undelete-output.log")
		fixLog := filepath.Join(a.opt.LogDir, "snapraid-undelete.log")
		for _, disk := range disks {
			root, list := roots[disk], groups[disk]
			if root == "" {
				return fmt.Errorf("%s isn't in snapraid.conf any more", disk)
			}
			for i := 0; i < len(list); i += 100 { // a few hundred paths per run keeps the command line short
				batch := list[i:min(len(list), i+100)]
				pre := beforeRestore(root, batch)
				args := []string{"-d", disk, "-m"}
				for _, p := range batch {
					args = append(args, "-f", snapFilter(p))
				}
				log(fmt.Sprintf("snapraid -d %s -m fix: %d file%s", disk, len(batch), plural(len(batch))))
				if _, err := a.runSnapraid(ctx, out, append(args, "-l", fixLog, "fix")...); err != nil {
					return err
				}
				f, err := os.Open(fixLog)
				if err != nil {
					return err
				}
				got, finished := parseFixLog(f)
				f.Close()
				if !finished && !a.jobs.stopWanted() {
					return fmt.Errorf("snapraid fix stopped before the end: %s", lastLines(out, 3))
				}
				uid, gid := a.layout().OwnerIDs()
				for _, g := range got {
					g.Time, g.How = now, "undelete"
					if g.Status == "recovered" {
						pre.own(root, g.Path, uid, gid)
					} else {
						pre.dropPartial(root, g.Path)
					}
					results = append(results, g)
					log(fmt.Sprintf("  %s: %s", g.Status, g.Path))
				}
				if a.jobs.stopWanted() {
					return errStopped
				}
			}
		}
		back, lost := 0, 0
		for _, r := range results {
			if r.Status == "recovered" {
				back++
			} else {
				lost++
			}
		}
		detail := fmt.Sprintf("%d of %d file%s brought back.", back, n, plural(n))
		if lost > 0 {
			detail += fmt.Sprintf(" %d couldn't be: parity no longer matches there, because files on other disks changed since the last sync.", lost)
		}
		a.jobs.setProgress(func(j *Job) { j.Detail = detail })
		level := notify.Success
		if lost > 0 {
			level = notify.Warning
		}
		a.notifyHost(level, "Undelete finished", detail)
		return nil
	})
	return err
}

// restorePrep is what was there before a restore: folders SnapRAID will
// make (they get the shares' owner too), and partial .unrecoverable files
// that were already there (only the ones this run leaves are removed).
type restorePrep struct {
	newDirs  map[string]bool
	partials map[string]bool
}

func beforeRestore(root string, paths []string) restorePrep {
	pre := restorePrep{newDirs: map[string]bool{}, partials: map[string]bool{}}
	for _, p := range paths {
		full := filepath.Join(root, p)
		if _, err := os.Lstat(full + ".unrecoverable"); err == nil {
			pre.partials[full] = true
		}
		for d := filepath.Dir(full); d != root && strings.HasPrefix(d, root+string(os.PathSeparator)); d = filepath.Dir(d) {
			if _, err := os.Stat(d); err != nil {
				pre.newDirs[d] = true
			}
		}
	}
	return pre
}

// own gives a restored file, and the folders made for it, the shares'
// owner: SnapRAID doesn't keep owners, so it restores as root, mode 600.
// The modes are the ones Reset owners and permissions sets (files 666,
// folders 777).
func (pre restorePrep) own(root, rel string, uid, gid int) {
	full := filepath.Join(root, rel)
	if fi, err := os.Lstat(full); err != nil || !fi.Mode().IsRegular() {
		return
	}
	_ = os.Lchown(full, uid, gid)
	_ = os.Chmod(full, 0o666)
	for d := filepath.Dir(full); pre.newDirs[d]; d = filepath.Dir(d) {
		_ = os.Lchown(d, uid, gid)
		_ = os.Chmod(d, 0o777)
	}
}

// dropPartial removes the .unrecoverable file a failed restore leaves,
// when it wasn't there before.
func (pre restorePrep) dropPartial(root, rel string) {
	full := filepath.Join(root, rel)
	if !pre.partials[full] {
		_ = os.Remove(full + ".unrecoverable")
	}
}

// heal rewrites the blocks scrubs found silent errors in, from parity
// (snapraid -e fix), then scrubs just those blocks again to confirm it
// (snapraid -p bad scrub), as SnapRAID's manual says. A healed file keeps
// its owner and mode: the blocks are rewritten in place.
func (a *Agent) heal(ctx context.Context) error {
	if why := a.recoveryBlocked(ctx); why != "" {
		return refuse("%s", why)
	}
	if badBlocks(a.parityStatus(ctx).Errors) == 0 {
		return refuse("No silent errors are recorded. A parity check (scrub) finds them.")
	}
	_, err := a.jobs.runFunc("parity-heal", "Healing silent errors", func(ctx context.Context, log func(string)) error {
		now := time.Now()
		out := filepath.Join(a.opt.LogDir, "snapraid-heal-output.log")
		fixLog := filepath.Join(a.opt.LogDir, "snapraid-heal.log")
		log("snapraid -e fix: rewriting the damaged blocks from parity")
		if _, err := a.runSnapraid(ctx, out, "-e", "-l", fixLog, "fix"); err != nil {
			return err
		}
		f, err := os.Open(fixLog)
		if err != nil {
			return err
		}
		got, finished := parseFixLog(f)
		f.Close()
		for i := range got {
			got[i].Time, got[i].How = now, "heal"
			log(fmt.Sprintf("  %s: %s/%s", got[i].Status, got[i].Disk, got[i].Path))
		}
		a.addRecovery(got)
		if a.jobs.stopWanted() {
			return errStopped
		}
		if !finished {
			return fmt.Errorf("snapraid fix stopped before the end: %s", lastLines(out, 3))
		}
		log("snapraid -p bad scrub: checking the healed blocks")
		rc, err := a.runSnapraid(ctx, filepath.Join(a.opt.LogDir, "snapraid-heal-scrub.log"), "-p", "bad", "scrub")
		if err != nil {
			return err
		}
		if a.jobs.stopWanted() {
			return errStopped
		}
		a.saveStatus(ctx) // now, while the disks spin: the errors should be gone
		lost := 0
		for _, g := range got {
			if g.Status != "recovered" {
				lost++
			}
		}
		detail := fmt.Sprintf("%d file%s healed.", len(got)-lost, plural(len(got)-lost))
		if lost > 0 {
			detail += fmt.Sprintf(" %d couldn't be.", lost)
		}
		if rc != 0 {
			detail += " The check of the healed blocks still found errors: see the log."
		}
		a.jobs.setProgress(func(j *Job) { j.Detail = detail })
		level := notify.Success
		if lost > 0 || rc != 0 {
			level = notify.Warning
		}
		a.notifyHost(level, "Healing finished", detail)
		return nil
	})
	return err
}

// ---------- API ----------

func (a *Agent) getDifferences(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, a.diffView(r.Context(), r.URL.Query()))
}

func (a *Agent) postDifferences(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Action string `json:"action"`
	}
	if err := readBody(r, &req); err != nil {
		writeErr(w, 400, "bad request")
		return
	}
	var err error
	switch req.Action {
	case "check":
		err = a.diffCheck(r.Context())
	default:
		err = refuse("Unknown action.")
	}
	if !answerErr(w, err) {
		writeJSON(w, 200, a.diffView(r.Context(), url.Values{}))
	}
}

func (a *Agent) getRecovery(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, a.recoveryView(r.Context()))
}

func (a *Agent) postRecovery(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Action   string      `json:"action"` // preview, undelete, heal
		Patterns []string    `json:"patterns"`
		Files    []DiffEntry `json:"files"`
	}
	if err := readBody(r, &req); err != nil {
		writeErr(w, 400, "bad request")
		return
	}
	ctx := r.Context()
	switch req.Action {
	case "preview":
		m, err := a.undeletePreview(req.Patterns)
		if !answerErr(w, err) {
			writeJSON(w, 200, map[string]any{"matches": m})
		}
		return
	case "undelete":
		if answerErr(w, a.undelete(ctx, req.Files)) {
			return
		}
	case "heal":
		if answerErr(w, a.heal(ctx)) {
			return
		}
	default:
		answerErr(w, refuse("Unknown action."))
		return
	}
	writeJSON(w, 200, a.recoveryView(ctx))
}

// answerErr writes an error as the answer (a refusal is a 409 with its
// message); false when there's none.
func answerErr(w http.ResponseWriter, err error) bool {
	if err == nil {
		return false
	}
	if rf, ok := errors.AsType[refusal](err); ok {
		writeErr(w, 409, rf.msg)
	} else {
		writeErr(w, 500, err.Error())
	}
	return true
}
