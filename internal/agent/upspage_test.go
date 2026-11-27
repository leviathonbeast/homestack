package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeUpsd answers NUT's protocol from a table (an unknown line gets ERR)
// and records what it was sent.
func fakeUpsd(t *testing.T, answers map[string][]string) (string, func() []string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	var mu sync.Mutex
	var got []string
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				r := bufio.NewReader(c)
				for {
					l, err := r.ReadString('\n')
					if err != nil {
						return
					}
					l = strings.TrimRight(l, "\n")
					mu.Lock()
					got = append(got, l)
					mu.Unlock()
					if l == "LOGOUT" {
						c.Write([]byte("OK Goodbye\n"))
						return
					}
					ans, ok := answers[l]
					if !ok {
						ans = []string{"ERR UNKNOWN-COMMAND"}
					}
					for _, a := range ans {
						c.Write([]byte(a + "\n"))
					}
				}
			}(c)
		}
	}()
	return ln.Addr().String(), func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(got)
	}
}

// A UPS like the CyberPower VP1600ELCD, with a dangerous variable and
// commands the page must never offer.
func upsHost(t *testing.T) (*Agent, func() []string) {
	t.Helper()
	addr, sent := fakeUpsd(t, map[string][]string{
		"LIST VAR cyberpower": {"BEGIN LIST VAR cyberpower", `VAR cyberpower battery.charge "100"`, `VAR cyberpower device.model "VP1600ELCD"`, `VAR cyberpower ups.status "OL"`, "END LIST VAR cyberpower"},
		"LIST RW cyberpower": {"BEGIN LIST RW cyberpower", `RW cyberpower input.transfer.high "260"`, `RW cyberpower ups.delay.shutdown "20"`,
			`RW cyberpower driver.flag.allow_killpower "0"`, `RW cyberpower battery.charge.low "40"`, "END LIST RW cyberpower"},
		"GET TYPE cyberpower input.transfer.high":         {"TYPE cyberpower input.transfer.high RW ENUM"},
		"GET VAR cyberpower input.transfer.high":          {`VAR cyberpower input.transfer.high "260"`},
		"GET DESC cyberpower input.transfer.high":         {`DESC cyberpower input.transfer.high "High voltage transfer point (V)"`},
		"LIST ENUM cyberpower input.transfer.high":        {"BEGIN LIST ENUM cyberpower input.transfer.high", `ENUM cyberpower input.transfer.high "260"`, `ENUM cyberpower input.transfer.high "270"`, "END LIST ENUM cyberpower input.transfer.high"},
		"GET TYPE cyberpower ups.delay.shutdown":          {"TYPE cyberpower ups.delay.shutdown RW STRING:10"},
		"GET VAR cyberpower ups.delay.shutdown":           {`VAR cyberpower ups.delay.shutdown "20"`},
		"GET DESC cyberpower ups.delay.shutdown":          {`DESC cyberpower ups.delay.shutdown "Interval to wait after shutdown with delay command (seconds)"`},
		"LIST CMD cyberpower":                             {"BEGIN LIST CMD cyberpower", "CMD cyberpower beeper.disable", "CMD cyberpower load.off", "CMD cyberpower shutdown.return", "CMD cyberpower test.battery.start.quick", "END LIST CMD cyberpower"},
		"GET CMDDESC cyberpower beeper.disable":           {`CMDDESC cyberpower beeper.disable "Disable the UPS beeper"`},
		"GET CMDDESC cyberpower test.battery.start.quick": {`CMDDESC cyberpower test.battery.start.quick "Start a quick battery test"`},
		"USERNAME homestack":                              {"OK"},
		"PASSWORD s3cret":                                 {"OK"},
		"SET TRACKING ON":                                 {"OK"},
		`SET VAR cyberpower input.transfer.high "270"`:    {"OK TRACKING 77"},
		"INSTCMD cyberpower beeper.disable":               {"OK TRACKING 78"},
		"GET TRACKING 77":                                 {"SUCCESS"},
		"GET TRACKING 78":                                 {"SUCCESS"},
	})
	dir := t.TempDir()
	pw := filepath.Join(dir, "homestack.password")
	os.WriteFile(pw, []byte("s3cret\n"), 0o600)
	r := &scriptRunner{out: map[string]string{
		"upsc -l localhost":         "Init SSL without certificate database\ncyberpower\n",
		"upsc cyberpower@localhost": "ups.status: OL\nbattery.charge: 100\nups.load: 23\n",
	}}
	a := New(Options{StateDir: dir, Runner: r, NUTAddr: addr, NUTPassword: pw})
	return a, sent
}

func TestNutFields(t *testing.T) {
	got := nutFields(`VAR ups ups.id "a \"quoted\" \\ name" ""`)
	if !slices.Equal(got, []string{"VAR", "ups", "ups.id", `a "quoted" \ name`, ""}) {
		t.Errorf("%q", got)
	}
	if q := nutQuote(`say "hi" \o/`); q != `"say \"hi\" \\o/"` {
		t.Errorf("quote %s", q)
	}
}

func TestUPSViewOffersOnlySafeThings(t *testing.T) {
	a, _ := upsHost(t)
	v := a.upsView(context.Background())
	if v.UPS == nil || !v.CanChange || v.Why != "" || len(v.Vars) != 3 {
		t.Fatalf("view: %+v", v)
	}
	var names []string
	for _, s := range v.Settings {
		names = append(names, s.Name)
	}
	// Not the driver's kill switch, and not the low battery level (that's
	// Homestack's shutdown setting).
	if !slices.Equal(names, []string{"input.transfer.high", "ups.delay.shutdown"}) {
		t.Errorf("settings %v", names)
	}
	if s := v.Settings[0]; s.Type != "enum" || !slices.Equal(s.Options, []string{"260", "270"}) || s.Value != "260" || s.Desc == "" {
		t.Errorf("enum setting %+v", s)
	}
	if s := v.Settings[1]; s.Type != "string" || s.MaxLen != 10 {
		t.Errorf("string setting %+v", s)
	}
	var cmds []string
	for _, c := range v.Commands {
		cmds = append(cmds, c.Name)
	}
	if !slices.Equal(cmds, []string{"test.battery.start.quick", "beeper.disable"}) { // tests first
		t.Errorf("commands %v (load.off and shutdown.return must never be offered)", cmds)
	}
}

func TestUPSChanges(t *testing.T) {
	a, sent := upsHost(t)
	ctx := context.Background()
	for _, c := range []struct{ name, value, want string }{
		{"driver.flag.allow_killpower", "1", "doesn't change"},
		{"battery.charge.low", "10", "doesn't change"},
		{"input.transfer.high", "300", "takes one of: 260, 270"},
	} {
		if err := a.upsSet(ctx, c.name, c.value); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("set %s=%s: %v", c.name, c.value, err)
		}
	}
	if err := a.upsCommand(ctx, "load.off"); err == nil || !strings.Contains(err.Error(), "doesn't run") {
		t.Errorf("load.off: %v", err)
	}
	for _, l := range sent() {
		if strings.HasPrefix(l, "SET VAR") || strings.HasPrefix(l, "INSTCMD") {
			t.Fatalf("a refused change reached upsd: %s", l)
		}
	}

	if err := a.upsSet(ctx, "input.transfer.high", "270"); err != nil {
		t.Fatal(err)
	}
	if err := a.upsCommand(ctx, "beeper.disable"); err != nil {
		t.Fatal(err)
	}
	log := strings.Join(sent(), "\n")
	for _, want := range []string{"USERNAME homestack\nPASSWORD s3cret\n", `SET VAR cyberpower input.transfer.high "270"` + "\nGET TRACKING 77", "INSTCMD cyberpower beeper.disable\nGET TRACKING 78"} {
		if !strings.Contains(log, want) {
			t.Errorf("upsd wasn't sent %q:\n%s", want, log)
		}
	}
	_, events := a.ups.snapshot()
	if len(events) != 2 || !strings.Contains(events[1].Text, "from 260 to 270") || events[0].Text != "Turned the beeper off." {
		t.Errorf("events %+v", events)
	}
}

// The NUT user can only run what the page offers: install.sh's instcmds
// are upsCommands.
func TestUPSCommandsMatchInstaller(t *testing.T) {
	m := regexp.MustCompile(`(?m)^\s*for cmd in (.+); do$`).FindStringSubmatch(readText("../../deploy/debian/ups/install.sh"))
	if m == nil {
		t.Fatal("no instcmds loop in deploy/debian/ups/install.sh")
	}
	if got := strings.Fields(m[1]); !slices.Equal(got, upsCommands) {
		t.Errorf("install.sh allows %v, the agent offers %v", got, upsCommands)
	}
}

// The shutdown settings go into the files install.sh writes, from its own
// templates.
func TestShutdownEdits(t *testing.T) {
	render := func(f string, pairs ...string) string {
		return strings.NewReplacer(pairs...).Replace(readText("../../deploy/debian/ups/" + f))
	}
	files := [3]string{
		readText("../../deploy/debian/ups/homestack-ups.conf"),
		render("ups.conf.in", "@LOW_CHARGE@", "40", "@LOW_RUNTIME@", "420"),
		render("upssched.conf.in", "@SHUTDOWN_AFTER@", "300"),
	}
	out, err := shutdownEdits(files, 600, 50, 900)
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range [][]string{
		{"UPS_SHUTDOWN_AFTER=600", "UPS_LOW_CHARGE=50", "UPS_LOW_RUNTIME=900"},
		{"override.battery.charge.low = 50", "override.battery.runtime.low = 900"},
		{"AT ONBATT * START-TIMER onbatt-shutdown 600"},
	} {
		for _, w := range want {
			if !strings.Contains(out[i], w) {
				t.Errorf("file %d has no %q:\n%s", i, w, out[i])
			}
		}
	}
	// Files install.sh didn't write are left alone.
	files[1] = "[cyberpower]\n  driver = usbhid-ups\n"
	if _, err := shutdownEdits(files, 600, 50, 900); err == nil || !strings.Contains(err.Error(), "override.battery.charge.low") {
		t.Errorf("no override line: %v", err)
	}
}

func TestUPSMonitor(t *testing.T) {
	m := &upsMonitor{path: filepath.Join(t.TempDir(), "ups.json")}
	f := func(v float64) *float64 { return &v }
	t0 := time.Date(2026, 11, 27, 9, 0, 0, 0, time.Local)
	m.observe(&UPS{Name: "u", Flags: []string{"OL"}, Charge: f(100), Load: f(20)}, t0)
	m.observe(&UPS{Name: "u", Flags: []string{"OL"}, Charge: f(100), Load: f(21)}, t0.Add(5*time.Second)) // same minute
	m.observe(&UPS{Name: "u", Flags: []string{"OB", "DISCHRG"}, Charge: f(97), Load: f(20)}, t0.Add(70*time.Second))
	m.observe(&UPS{Name: "u", Flags: []string{"OB", "DISCHRG", "LB"}, Charge: f(39)}, t0.Add(140*time.Second))
	m.observe(&UPS{Name: "u", Error: "Can't read the UPS: Data stale"}, t0.Add(200*time.Second))
	m.observe(&UPS{Name: "u", Flags: []string{"OL", "CHRG"}, Charge: f(40)}, t0.Add(260*time.Second))
	h, ev := m.snapshot()
	if len(h) != 4 {
		t.Errorf("points: %d (one a minute, none without contact)", len(h))
	}
	var texts []string
	for _, e := range slices.Backward(ev) {
		texts = append(texts, e.Text)
	}
	want := []string{"Power cut: running on battery. Battery 97%.", "Battery low. Battery 39%.", "Lost contact with the UPS.", "In contact with the UPS again."}
	if len(texts) != len(want) {
		t.Fatalf("events %q", texts)
	}
	for i := range want {
		if !strings.HasPrefix(texts[i], want[i]) {
			t.Errorf("event %d: %q, want %q", i, texts[i], want[i])
		}
	}
	// A day later the old readings go; the events stay (and are saved).
	m.observe(&UPS{Name: "u", Flags: []string{"OL"}, Charge: f(100)}, t0.Add(25*time.Hour))
	if h, _ := m.snapshot(); len(h) != 1 {
		t.Errorf("after a day: %d points", len(h))
	}
	again := &upsMonitor{path: m.path}
	if _, ev := again.snapshot(); len(ev) != 4 {
		t.Errorf("saved events: %d", len(ev))
	}
}

// Before the first reading or event the page still gets lists, not null
// (it crashed on a fresh install when events was null).
func TestUPSViewSendsLists(t *testing.T) {
	a, _ := upsHost(t)
	b, err := json.Marshal(a.upsView(context.Background()))
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{`"history":[]`, `"events":[]`} {
		if !strings.Contains(string(b), k) {
			t.Errorf("no %s in %s", k, b)
		}
	}
	none := New(Options{StateDir: t.TempDir(), Runner: &scriptRunner{out: map[string]string{}}})
	b, _ = json.Marshal(none.upsView(context.Background()))
	for _, k := range []string{`"ups":null`, `"vars":[]`, `"settings":[]`, `"commands":[]`, `"history":[]`, `"events":[]`} {
		if !strings.Contains(string(b), k) {
			t.Errorf("without NUT, no %s in %s", k, b)
		}
	}
}

// The battery's date is kept in the settings file (and so in backups).
func TestBatteryDate(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "etc/default"), 0o755)
	conf := filepath.Join(root, "etc/default/homestack-ups")
	os.WriteFile(conf, []byte(readText("../../deploy/debian/ups/homestack-ups.conf")), 0o644)
	a := New(Options{StateDir: t.TempDir(), SysRoot: root, Runner: &scriptRunner{out: map[string]string{}}})

	if a.upsBatteryDate() != "" {
		t.Fatal("the template sets no date")
	}
	for _, bad := range []string{"1/3/2024", "2024-13-01", time.Now().AddDate(0, 1, 0).Format(time.DateOnly), "1999-12-31"} {
		if err := a.upsSetBatteryDate(bad); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
	if err := a.upsSetBatteryDate("2024-03-01"); err != nil {
		t.Fatal(err)
	}
	text := readText(conf)
	if a.upsBatteryDate() != "2024-03-01" || strings.Count(text, "UPS_BATTERY_DATE=") != 1 || !strings.Contains(text, "UPS_SHUTDOWN_AFTER=300") {
		t.Errorf("after setting:\n%s", text)
	}
	if err := a.upsSetBatteryDate(""); err != nil || a.upsBatteryDate() != "" {
		t.Errorf("clear: %v %q", err, a.upsBatteryDate())
	}
	// A settings file from before the date existed gets the line added.
	os.WriteFile(conf, []byte("UPS_SHUTDOWN_AFTER=300\nUPS_LOW_CHARGE=40\nUPS_LOW_RUNTIME=420"), 0o644)
	if err := a.upsSetBatteryDate("2023-11-20"); err != nil || a.upsBatteryDate() != "2023-11-20" || !strings.HasPrefix(readText(conf), "UPS_SHUTDOWN_AFTER=300\nUPS_LOW_CHARGE=40\nUPS_LOW_RUNTIME=420\n") {
		t.Errorf("added: %v\n%s", err, readText(conf))
	}
	os.Remove(conf)
	if err := a.upsSetBatteryDate("2024-03-01"); err == nil {
		t.Error("set without the settings file")
	}
}
