package agent

import (
	"context"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// Lines as SnapRAID 15.2 writes them with -l (scan.c), escapes included.
const testDiffLog = `version:15.2
scan:equal:d1:Media/kept.mkv
scan:update:d1:Media/Film (2021)/a.mkv: 300000 1796250862.770840152 -> 300000 1796250864.902840435
scan:add:d2:Music/new.flac
scan:add:d2:Music/time 10\d30, part\\1.txt
scan:move:d1:Media/c.mkv:Media/c-renamed.mkv
scan:relocate:d2:Music/song.flac:d1:Moved/song.flac
scan:copy:d1:Media/x.bin:d2:Media/x.bin
scan:remove:d1:Media/Film [1080p].mkv
scan:remove:d2:Music/odd name, with "quotes".txt
summary:equal:29430
summary:added:2
summary:removed:2
summary:updated:1
summary:moved:1
summary:copied:1
summary:relocated:1
summary:restored:0
summary:exit:diff
`

func TestParseDiffLog(t *testing.T) {
	d, err := parseDiffLog(strings.NewReader(testDiffLog))
	if err != nil {
		t.Fatal(err)
	}
	want := []DiffEntry{
		{Kind: "updated", Disk: "d1", Path: "Media/Film (2021)/a.mkv"},
		{Kind: "added", Disk: "d2", Path: "Music/new.flac"},
		{Kind: "added", Disk: "d2", Path: `Music/time 10:30, part\1.txt`},
		{Kind: "moved", Disk: "d1", Path: "Media/c-renamed.mkv", FromDisk: "d1", FromPath: "Media/c.mkv"},
		{Kind: "relocated", Disk: "d1", Path: "Moved/song.flac", FromDisk: "d2", FromPath: "Music/song.flac"},
		{Kind: "copied", Disk: "d2", Path: "Media/x.bin", FromDisk: "d1", FromPath: "Media/x.bin"},
		{Kind: "removed", Disk: "d1", Path: "Media/Film [1080p].mkv"},
		{Kind: "removed", Disk: "d2", Path: `Music/odd name, with "quotes".txt`},
	}
	if !slices.Equal(d.Entries, want) {
		t.Errorf("entries\n got %+v\nwant %+v", d.Entries, want)
	}
	if d.Counts["equal"] != 29430 || d.Counts["removed"] != 2 || d.Counts["relocated"] != 1 || len(d.Counts) != 8 {
		t.Errorf("counts %v", d.Counts)
	}
	if s := diffSummary(d.Counts); s != "2 added, 2 removed, 1 updated, 1 moved, 1 copied, 1 relocated" {
		t.Errorf("summary %q", s)
	}
}

func TestUnescapeAndFilter(t *testing.T) {
	if got := unescapeTag(`a\db\\c\nd\re`); got != "a:b\\c\nd\re" {
		t.Errorf("unescape %q", got)
	}
	// Checked against SnapRAID 15.2: escaped, these match only themselves.
	for in, want := range map[string]string{
		"Media/Film [1080p].mkv": `/Media/Film \[1080p\].mkv`,
		"Media/star*name?.mkv":   `/Media/star\*name\?.mkv`,
		`Music/a\b.txt`:          `/Music/a\\b.txt`,
		"Media/plain (2021).mkv": "/Media/plain (2021).mkv",
	} {
		if got := snapFilter(in); got != want {
			t.Errorf("snapFilter(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestMatchPattern(t *testing.T) {
	cases := []struct {
		pat, path string
		want      bool
	}{
		{"*.mp4", "Media/Home/clip.mp4", true},
		{"*.mp4", "Media/Home/clip.mkv", false},
		{"clip.mp4", "Media/Home/clip.mp4", true},
		{"family_docs/", "Docs/family_docs/2024/tax.pdf", true},
		{"family_docs/", "Docs/family_docs", false}, // the folder itself isn't a file in it
		{"family_docs/*", "Docs/family_docs/tax.pdf", true},
		{"family_docs/*", "Docs/family_docs/2024/tax.pdf", false}, // * doesn't reach across a /
		{"Home/*.mp4", "Media/Home/clip.mp4", true},
		{"/Media/Home/clip.mp4", "Media/Home/clip.mp4", true},
		{"/Home/clip.mp4", "Media/Home/clip.mp4", false}, // anchored at the disk's root
		{"/Media/", "Media/Home/clip.mp4", true},
		{"Film [1080p].mkv", "Media/Film [1080p].mkv", false}, // [..] is a set, as in any glob
		{"Film [[]1080p].mkv", "Media/Film [1080p].mkv", true},
		{"", "Media/a", false},
		{"[", "Media/[", false}, // invalid: matches nothing
	}
	for _, c := range cases {
		if got := matchPattern(c.pat, c.path); got != c.want {
			t.Errorf("matchPattern(%q, %q) = %v", c.pat, c.path, got)
		}
	}
}

func diffHost(t *testing.T) *Agent {
	t.Helper()
	dir := t.TempDir()
	conf := filepath.Join(dir, "snapraid.conf")
	os.WriteFile(conf, []byte("parity /mnt/parity1/snapraid.parity\ncontent /var/snapraid.content\ndata d1 /mnt/disk1/\ndata d2 /mnt/disk2/\n"), 0o644)
	t.Setenv("HOMESTACK_SNAPRAID_CONF", conf)
	r := &scriptRunner{out: map[string]string{"findmnt --mountpoint": "TARGET\n"}}
	a := New(Options{StateDir: dir, LogDir: dir, Runner: r})
	os.WriteFile(a.diffLog(), []byte(testDiffLog), 0o644)
	os.WriteFile(a.diffLog()+".by", []byte("sync\n"), 0o644)
	return a
}

func TestDiffView(t *testing.T) {
	a := diffHost(t)
	ctx := context.Background()
	v := a.diffView(ctx, url.Values{})
	if !v.Current || v.By != "sync" || v.Total != 8 || v.Listed != 8 || !slices.Equal(v.Disks, []string{"d1", "d2"}) || v.Recover != "" {
		t.Fatalf("view: %+v", v)
	}
	v = a.diffView(ctx, url.Values{"kind": {"removed"}, "disk": {"d2"}})
	if v.Total != 1 || v.Entries[0].Path != `Music/odd name, with "quotes".txt` {
		t.Errorf("filtered: %+v", v.Entries)
	}
	// The disk filter finds a move from that disk too.
	if v = a.diffView(ctx, url.Values{"disk": {"d2"}, "kind": {"relocated"}}); v.Total != 1 {
		t.Errorf("relocated from d2: %d", v.Total)
	}
	if v = a.diffView(ctx, url.Values{"q": {"FILM"}}); v.Total != 2 {
		t.Errorf("search: %d", v.Total)
	}
	if v = a.diffView(ctx, url.Values{"offset": {"6"}, "limit": {"5"}}); v.Offset != 6 || len(v.Entries) != 2 {
		t.Errorf("paging: %d %d", v.Offset, len(v.Entries))
	}
	// A sync since puts them into parity: nothing current to list or bring back.
	a.jobs.recordResult("parity-sync", JobResult{Finished: time.Now().Add(time.Minute), OK: true})
	if v = a.diffView(ctx, url.Values{}); v.Current || len(v.Entries) != 0 || v.Counts["removed"] != 2 {
		t.Errorf("after a sync: %+v", v)
	}
	if _, err := a.undeletePreview([]string{"*.mkv"}); err == nil || !strings.Contains(err.Error(), "Check for differences first") {
		t.Errorf("preview after a sync: %v", err)
	}
}

func TestUndeleteChecks(t *testing.T) {
	a := diffHost(t)
	ctx := context.Background()
	m, err := a.undeletePreview([]string{"*.mkv", "", "  Music/  "})
	if err != nil || len(m) != 2 { // the removed .mkv, and the removed file in Music
		t.Fatalf("preview: %v %+v", err, m)
	}
	if _, err := a.undeletePreview([]string{"  "}); err == nil {
		t.Error("an empty preview")
	}
	// Only files the diff says were removed: not an added one, not a made-up one.
	for _, f := range []DiffEntry{{Disk: "d2", Path: "Music/new.flac"}, {Disk: "d1", Path: "etc/passwd"}, {Disk: "d2", Path: "Media/Film [1080p].mkv"}} {
		if err := a.undelete(ctx, []DiffEntry{f}); err == nil || !strings.Contains(err.Error(), "isn't among the files removed") {
			t.Errorf("%s on %s: %v", f.Path, f.Disk, err)
		}
	}
	// Every disk has to be there.
	a.run.(*scriptRunner).out = map[string]string{"findmnt --mountpoint /mnt/disk1": "TARGET\n"}
	if why := a.recoveryBlocked(ctx); !strings.Contains(why, "d2 (/mnt/disk2/) isn't mounted") {
		t.Errorf("blocked: %q", why)
	}
	if err := a.undelete(ctx, []DiffEntry{{Disk: "d1", Path: "Media/Film [1080p].mkv"}}); err == nil {
		t.Error("undelete with a disk missing")
	}
}

func TestParseFixLogAndBadBlocks(t *testing.T) {
	got, done := parseFixLog(strings.NewReader("status:recovered:d1:Media/Film [1080p].mkv\nstatus:unrecoverable:d1:Media/a\\db.mkv\nstatus:correct:d2:x\nsummary:exit:unrecoverable\n"))
	if !done || len(got) != 2 || got[0].Status != "recovered" || got[1].Path != "Media/a:b.mkv" {
		t.Errorf("%v %+v", done, got)
	}
	if _, done := parseFixLog(strings.NewReader("status:recovered:d1:a\n")); done {
		t.Error("finished without summary:exit")
	}
	if badBlocks("DANGER! In the array there are 3 errors!") != 3 || badBlocks("No error detected.") != 0 {
		t.Error("badBlocks")
	}
}

// A restored file, and the folders made for it, get the shares' owner; a
// failed restore's partial file goes, unless it was there before.
func TestRestoreOwnersAndPartials(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "Media"), 0o755)
	os.WriteFile(filepath.Join(root, "Media/old.unrecoverable"), []byte("x"), 0o600)
	paths := []string{"Media/New/Deep/a.mkv", "Media/b.mkv", "Media/old", "Media/gone"}
	pre := beforeRestore(root, paths)
	if !pre.newDirs[filepath.Join(root, "Media/New")] || !pre.newDirs[filepath.Join(root, "Media/New/Deep")] || pre.newDirs[filepath.Join(root, "Media")] {
		t.Errorf("new dirs %v", pre.newDirs)
	}
	// What SnapRAID does: makes the folders and files as root, 0755/0600.
	os.MkdirAll(filepath.Join(root, "Media/New/Deep"), 0o755)
	os.WriteFile(filepath.Join(root, "Media/New/Deep/a.mkv"), []byte("a"), 0o600)
	os.WriteFile(filepath.Join(root, "Media/gone.unrecoverable"), nil, 0o600)
	uid, gid := os.Getuid(), os.Getgid()
	pre.own(root, "Media/New/Deep/a.mkv", uid, gid)
	for p, mode := range map[string]os.FileMode{"Media/New/Deep/a.mkv": 0o666, "Media/New/Deep": 0o777, "Media/New": 0o777, "Media": 0o755} {
		if fi, _ := os.Stat(filepath.Join(root, p)); fi.Mode().Perm() != mode {
			t.Errorf("%s is %o, want %o", p, fi.Mode().Perm(), mode)
		}
	}
	pre.dropPartial(root, "Media/gone")
	pre.dropPartial(root, "Media/old")
	if _, err := os.Stat(filepath.Join(root, "Media/gone.unrecoverable")); err == nil {
		t.Error("this run's partial file is still there")
	}
	if _, err := os.Stat(filepath.Join(root, "Media/old.unrecoverable")); err != nil {
		t.Error("a partial file from before was removed")
	}
}
