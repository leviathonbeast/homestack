package agent

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const wearConf = `# snapraid.conf
parity /mnt/parity1/snapraid.parity
2-parity /mnt/parity2/snapraid.parity
content /mnt/disk1/snapraid.content
content /var/snapraid/snapraid.content
content /mnt/disk2/snapraid.content
data d1 /mnt/disk1/
data d2 /mnt/disk2/
exclude *.tmp
`

// The status is read from a content file off the array when there is one:
// told from the paths alone.
func TestStatusContentOrder(t *testing.T) {
	dir := t.TempDir()
	conf := filepath.Join(dir, "snapraid.conf")
	os.WriteFile(conf, []byte(wearConf), 0o644)
	c, err := readSnapConf(conf)
	if err != nil {
		t.Fatal(err)
	}
	for p, want := range map[string]bool{
		"/mnt/disk1/snapraid.content": true, "/mnt/parity2/x": true, "/var/snapraid/snapraid.content": false,
		"/mnt/disk10/x": false, "/mnt/disk1": false, "/mnt/cache/snapraid.content": false,
	} {
		if c.onArray(p) != want {
			t.Errorf("onArray(%s) = %v", p, !want)
		}
	}
	want := []string{"/var/snapraid/snapraid.content", "/mnt/disk1/snapraid.content", "/mnt/disk2/snapraid.content"}
	if got := c.statusContent(); !slices.Equal(got, want) {
		t.Errorf("order %v", got)
	}

	t.Setenv("HOMESTACK_SNAPRAID_CONF", conf)
	a := New(Options{StateDir: dir, LogDir: dir})
	path, done := a.statusConf()
	if path == conf {
		t.Fatal("the content files need reordering, but the original was used")
	}
	text := readText(path)
	if !strings.Contains(text, "exclude *.tmp") || !strings.Contains(text, "2-parity /mnt/parity2/snapraid.parity") {
		t.Errorf("the rest of the config wasn't kept:\n%s", text)
	}
	if i, j := strings.Index(text, "content /var/snapraid"), strings.Index(text, "content /mnt/disk1"); i < 0 || j < i {
		t.Errorf("off-array content not first:\n%s", text)
	}
	done()
	if _, err := os.Stat(path); err == nil {
		t.Error("the copy wasn't removed")
	}

	// Already in order: the file itself.
	os.WriteFile(conf, []byte(strings.Replace(wearConf, "content /mnt/disk1/snapraid.content\n", "", 1)), 0o644)
	if path, _ := a.statusConf(); path != conf {
		t.Errorf("used %s, not the original", path)
	}
}

// The content file's time comes from the copies off the array.
func TestContentTimeOffArray(t *testing.T) {
	dir := t.TempDir()
	off, on := filepath.Join(dir, "boot", "snapraid.content"), filepath.Join(dir, "disk1", "snapraid.content")
	os.MkdirAll(filepath.Dir(off), 0o755)
	os.MkdirAll(filepath.Dir(on), 0o755)
	os.WriteFile(off, nil, 0o644)
	os.WriteFile(on, nil, 0o644)
	old, newer := time.Now().Add(-time.Hour).Truncate(time.Second), time.Now().Truncate(time.Second)
	os.Chtimes(off, old, old)
	os.Chtimes(on, newer, newer)
	c := &snapConf{content: []string{on, off}, data: []ParityDisk{{Name: "d1", Path: filepath.Join(dir, "disk1") + "/"}}}
	if got := c.contentTime(); !got.Equal(old) {
		t.Errorf("%v: the copy on the data disk was looked at", got)
	}
	c.content = []string{on} // none off the array: not looked at
	if got := c.contentTime(); !got.IsZero() {
		t.Errorf("%v: the copy on the data disk was looked at", got)
	}
}

// The Storage page asks for the parity slots every 30 seconds: they mustn't
// probe a disk (findmnt's UUID column, blkid). The UUID is udev's link.
func TestParitySlotsDontProbe(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "dev/disk/by-uuid"), 0o755)
	os.WriteFile(filepath.Join(root, "dev/sdh1"), nil, 0o644)
	os.WriteFile(filepath.Join(root, "dev/sdj1"), nil, 0o644)
	os.Symlink("../../sdh1", filepath.Join(root, "dev/disk/by-uuid/1111-aaaa"))
	os.Symlink("../../sdj1", filepath.Join(root, "dev/disk/by-uuid/2222-bbbb"))
	r := &scriptRunner{out: map[string]string{
		"findmnt -rno SOURCE,FSTYPE --mountpoint /mnt/parity1": "/dev/sdh1 ext4\n",
		"lsblk -no PKNAME /dev/sdh1":                           "sdh\n",
		"lsblk -no PKNAME /dev/sdj1":                           "sdj\n",
	}}
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(root, "etc"), 0o755)
	os.WriteFile(filepath.Join(root, "etc/fstab"), []byte("UUID=2222-bbbb /mnt/parity2 ext4 defaults 0 2\n"), 0o644)
	a := New(Options{StateDir: dir, LogDir: dir, Runner: r, SysRoot: root})
	conf := &snapConf{parity: []ParityDisk{{Name: "parity", Path: "/mnt/parity1/snapraid.parity"}, {Name: "2-parity", Path: "/mnt/parity2/snapraid.parity"}}}
	disks := []Disk{{Name: "sdh", Serial: "P1"}, {Name: "sdj", Serial: "P2"}}
	got := a.paritySlots(context.Background(), conf, disks)
	for _, line := range r.ran {
		if strings.Contains(line, "UUID") || strings.HasPrefix(line, "blkid") {
			t.Errorf("probed a disk: %s", line)
		}
	}
	if len(got) != 2 || !got[0].Mounted || got[0].UUID != "1111-aaaa" || got[0].DevName != "sdh" {
		t.Fatalf("parity 1: %+v", got)
	}
	if got[1].Mounted || got[1].DevName != "sdj" || got[1].UUID != "2222-bbbb" {
		t.Errorf("parity 2, not mounted, found by udev's link: %+v", got[1])
	}
	if a.byUUID("../../etc") != "" || a.byUUID("nope") != "" {
		t.Error("byUUID took a path, or found a missing disk")
	}
}
