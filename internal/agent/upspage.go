package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The UPS page: everything NUT reports, the last day of readings and the
// UPS's events, the settings and commands Homestack may use on this model,
// and Homestack's own shutdown settings.

// What Homestack may change on a UPS: settings that tune it, never ones
// that cut power or reach the driver (driver.flag.allow_killpower). The
// battery's low charge and runtime are Homestack's shutdown settings
// (overrides in ups.conf), so they're changed there instead.
var upsSettable = []string{
	"input.transfer.high", "input.transfer.low",
	"input.transfer.boost.low", "input.transfer.boost.high",
	"input.transfer.trim.low", "input.transfer.trim.high",
	"input.sensitivity", "battery.charge.warning",
	"ups.delay.shutdown", "ups.delay.start", "ups.test.interval",
	"battery.date", "battery.mfr.date", "ups.id",
}

// The commands Homestack offers: tests and the beeper. Never a shutdown or
// load command, and Homestack's NUT user can't run those either: its
// instcmds in deploy/debian/ups/install.sh are this same list (a test
// checks they match).
var upsCommands = []string{
	"test.battery.start.quick", "test.battery.start.deep", "test.battery.stop",
	"test.panel.start", "test.panel.stop",
	"beeper.enable", "beeper.disable", "beeper.mute", "beeper.toggle",
}

var upsCommandDone = map[string]string{
	"test.battery.start.quick": "Started a quick battery test.",
	"test.battery.start.deep":  "Started a deep battery test (it runs the battery down).",
	"test.battery.stop":        "Stopped the battery test.",
	"test.panel.start":         "Started the front panel test.",
	"test.panel.stop":          "Stopped the front panel test.",
	"beeper.enable":            "Turned the beeper on.",
	"beeper.disable":           "Turned the beeper off.",
	"beeper.mute":              "Muted the beeper until the next alarm.",
	"beeper.toggle":            "Switched the beeper on or off.",
}

// ---------- History and events ----------

// UPSPoint is one minute's reading.
type UPSPoint struct {
	T       int64    `json:"t"` // unix seconds
	Charge  *float64 `json:"c,omitempty"`
	Load    *float64 `json:"l,omitempty"`
	Runtime *int     `json:"r,omitempty"`
	InputV  *float64 `json:"v,omitempty"`
	Power   *float64 `json:"w,omitempty"`
}

// UPSEvent is something that happened: the power, the battery, a test, the
// connection, or a change made here.
type UPSEvent struct {
	Time  time.Time `json:"time"`
	Level string    `json:"level"` // info, success, warning, error
	Text  string    `json:"text"`
}

const (
	upsKeep   = 24 * time.Hour
	upsEvents = 200
)

// upsMonitor keeps the last day of readings (one a minute) and the UPS's
// events, from the status the agent reads every few seconds anyway. Saved
// in the state folder, so a restart doesn't lose them.
type upsMonitor struct {
	mu      sync.Mutex
	path    string
	loaded  bool
	history []UPSPoint
	events  []UPSEvent
	prev    *UPS
	saved   time.Time

	applying bool   // shutdown settings are being applied (NUT restarts)
	applyErr string // why the last try didn't take
}

type upsSaved struct {
	History []UPSPoint `json:"history"`
	Events  []UPSEvent `json:"events"`
}

func (m *upsMonitor) load() {
	if m.loaded {
		return
	}
	m.loaded = true
	var s upsSaved
	if b, err := os.ReadFile(m.path); err == nil && json.Unmarshal(b, &s) == nil {
		m.history, m.events = s.History, s.Events
	}
}

func (m *upsMonitor) save(now time.Time) {
	m.saved = now
	if b, err := json.Marshal(upsSaved{m.history, m.events}); err == nil {
		_ = writeFileAtomic(m.path, b, 0o640)
	}
}

// observe takes a reading: a point a minute, and an event when something
// changed since the last one. nil means NUT isn't set up.
func (m *upsMonitor) observe(u *UPS, now time.Time) {
	if u == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.load()
	changed := m.compare(m.prev, u, now)
	m.prev = u
	if n := len(m.history); u.Error == "" && (n == 0 || now.Unix()-m.history[n-1].T >= 60) {
		m.history = append(m.history, UPSPoint{T: now.Unix(), Charge: u.Charge, Load: u.Load, Runtime: u.Runtime, InputV: u.InputV, Power: u.Power})
		cut := now.Add(-upsKeep).Unix()
		i := 0
		for i < len(m.history) && m.history[i].T < cut {
			i++
		}
		m.history = m.history[i:]
	}
	if changed || now.Sub(m.saved) > 10*time.Minute {
		m.save(now)
	}
}

func (m *upsMonitor) add(now time.Time, level, text string) {
	m.events = append([]UPSEvent{{Time: now, Level: level, Text: text}}, m.events...)
	if len(m.events) > upsEvents {
		m.events = m.events[:upsEvents]
	}
}

// note records a change made from the page.
func (m *upsMonitor) note(level, text string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.load()
	now := time.Now()
	m.add(now, level, text)
	m.save(now)
}

func (m *upsMonitor) compare(p, u *UPS, now time.Time) bool {
	if p == nil {
		return false // the first reading since the agent started
	}
	n := len(m.events)
	switch {
	case u.Error != "" && p.Error == "":
		m.add(now, "warning", "Lost contact with the UPS. "+u.Error)
	case u.Error == "" && p.Error != "":
		m.add(now, "success", "In contact with the UPS again.")
	}
	if u.Error != "" || p.Error != "" {
		return len(m.events) != n
	}
	had, has := map[string]bool{}, map[string]bool{}
	for _, f := range p.Flags {
		had[f] = true
	}
	for _, f := range u.Flags {
		has[f] = true
	}
	on := func(f string) bool { return has[f] && !had[f] }
	readings := ""
	if u.Charge != nil {
		readings += fmt.Sprintf(" Battery %.0f%%", *u.Charge)
		if u.Runtime != nil {
			readings += fmt.Sprintf(", about %d min left", *u.Runtime/60)
		}
		readings += "."
	}
	if on("OB") {
		m.add(now, "warning", "Power cut: running on battery."+readings)
	}
	if had["OB"] && !has["OB"] {
		m.add(now, "success", "Power is back: running on mains."+readings)
	}
	if on("LB") {
		m.add(now, "error", "Battery low."+readings)
	}
	if on("RB") {
		m.add(now, "warning", "The UPS says its battery needs replacing.")
	}
	if on("OVER") {
		m.add(now, "error", "Overloaded: what's plugged in draws more than the UPS can supply.")
	}
	if on("CAL") {
		m.add(now, "info", "Runtime calibration started.")
	}
	if u.TestResult != p.TestResult && u.TestResult != "" {
		level := "success"
		if low := strings.ToLower(u.TestResult); strings.Contains(low, "fail") || strings.Contains(low, "warn") || strings.Contains(low, "abort") {
			level = "error"
		} else if strings.Contains(low, "progress") {
			level = "info"
		}
		m.add(now, level, "Self-test: "+u.TestResult+".")
	}
	return len(m.events) != n
}

func (m *upsMonitor) snapshot() ([]UPSPoint, []UPSEvent) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.load()
	// Lists, never null, even before the first reading or event.
	h, e := slices.Clone(m.history), slices.Clone(m.events)
	if h == nil {
		h = []UPSPoint{}
	}
	if e == nil {
		e = []UPSEvent{}
	}
	return h, e
}

// ---------- The page ----------

// UPSVar is one value NUT reports.
type UPSVar struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// UPSSetting is a setting the UPS lets NUT change, and Homestack offers.
type UPSSetting struct {
	Name    string   `json:"name"`
	Desc    string   `json:"desc"`
	Type    string   `json:"type"` // number, string, enum, range
	Value   string   `json:"value"`
	Options []string `json:"options,omitempty"` // enum
	Min     *float64 `json:"min,omitempty"`     // range
	Max     *float64 `json:"max,omitempty"`
	MaxLen  int      `json:"maxLen,omitempty"` // string
}

// UPSCommand is an instant command the UPS has, and Homestack offers.
type UPSCommand struct {
	Name string `json:"name"`
	Desc string `json:"desc"`
}

// UPSShutdown is Homestack's own shutdown settings
// (/etc/default/homestack-ups, applied to NUT's files).
type UPSShutdown struct {
	After      int    `json:"after"`      // seconds on battery before shutting down
	LowCharge  int    `json:"lowCharge"`  // or straight away at this battery %
	LowRuntime int    `json:"lowRuntime"` // or at this many seconds left
	Why        string `json:"why,omitempty"`
}

// UPSView is everything the UPS page shows.
type UPSView struct {
	UPS       *UPS         `json:"ups"` // nil: NUT isn't set up
	Vars      []UPSVar     `json:"vars"`
	Settings  []UPSSetting `json:"settings"`
	Commands  []UPSCommand `json:"commands"`
	History   []UPSPoint   `json:"history"`
	Events    []UPSEvent   `json:"events"`
	Shutdown  *UPSShutdown `json:"shutdown,omitempty"`
	CanChange bool         `json:"canChange"`     // Homestack's NUT user is set up
	Why       string       `json:"why,omitempty"` // why the UPS's settings can't be read or changed
	Applying  bool         `json:"applying"`      // the shutdown settings are being applied
	ApplyErr  string       `json:"applyError,omitempty"`
	// When the battery was put in, as set on the page (YYYY-MM-DD; "" when
	// it isn't). Kept in the settings file, so backups have it too.
	BatteryDate string `json:"batteryDate,omitempty"`
}

func (a *Agent) upsView(ctx context.Context) UPSView {
	v := UPSView{UPS: a.upsStatus(ctx), Vars: []UPSVar{}, Settings: []UPSSetting{}, Commands: []UPSCommand{}}
	v.History, v.Events = a.ups.snapshot()
	a.ups.mu.Lock()
	v.Applying, v.ApplyErr = a.ups.applying, a.ups.applyErr
	a.ups.mu.Unlock()
	v.Shutdown = a.upsShutdown()
	v.BatteryDate = a.upsBatteryDate()
	if v.UPS == nil {
		return v
	}
	v.CanChange = a.nutPassword() != ""
	if !v.CanChange {
		v.Why = "Homestack's NUT user isn't set up, so the UPS's settings and tests are read-only here. Rerun deploy/debian/ups/install.sh to add it."
	}
	n, err := a.nutDial(ctx)
	if err != nil {
		v.Why, v.CanChange = err.Error(), false
		return v
	}
	defer n.close()
	ups := v.UPS.Name
	if rows, err := n.list("VAR " + ups); err == nil {
		for _, r := range rows {
			if len(r) >= 4 {
				v.Vars = append(v.Vars, UPSVar{Name: r[2], Value: r[3]})
			}
		}
	} else {
		v.Why, v.CanChange = "Can't read the UPS: "+err.Error(), false
		return v
	}
	if rows, err := n.list("RW " + ups); err == nil {
		for _, r := range rows {
			if len(r) >= 3 && slices.Contains(upsSettable, r[2]) {
				if s, err := n.setting(ups, r[2]); err == nil {
					v.Settings = append(v.Settings, s)
				}
			}
		}
	}
	slices.SortFunc(v.Settings, func(x, y UPSSetting) int { return strings.Compare(x.Name, y.Name) })
	if rows, err := n.list("CMD " + ups); err == nil {
		for _, r := range rows {
			if len(r) >= 3 && slices.Contains(upsCommands, r[2]) {
				c := UPSCommand{Name: r[2]}
				if f, err := n.get("CMDDESC " + ups + " " + r[2]); err == nil && len(f) > 0 {
					c.Desc = f[0]
				}
				v.Commands = append(v.Commands, c)
			}
		}
	}
	// In upsCommands' order, not NUT's alphabetical one: the quick battery
	// test before the deep one that runs the battery down.
	slices.SortFunc(v.Commands, func(x, y UPSCommand) int {
		return slices.Index(upsCommands, x.Name) - slices.Index(upsCommands, y.Name)
	})
	return v
}

// setting reads one of the UPS's changeable settings: its value, what it
// is, and what it takes.
func (n *nutClient) setting(ups, name string) (UPSSetting, error) {
	s := UPSSetting{Name: name, Type: "string"}
	f, err := n.get("TYPE " + ups + " " + name)
	if err != nil {
		return s, err
	}
	if !slices.Contains(f, "RW") {
		return s, nutErr{"READONLY"}
	}
	for _, t := range f {
		switch {
		case t == "ENUM":
			s.Type = "enum"
		case t == "RANGE":
			s.Type = "range"
		case t == "NUMBER":
			s.Type = "number"
		case strings.HasPrefix(t, "STRING:"):
			s.MaxLen = atoi(strings.TrimPrefix(t, "STRING:"))
		}
	}
	if f, err := n.get("VAR " + ups + " " + name); err == nil && len(f) > 0 {
		s.Value = f[0]
	}
	if f, err := n.get("DESC " + ups + " " + name); err == nil && len(f) > 0 && f[0] != "Description unavailable" {
		s.Desc = f[0]
	}
	switch s.Type {
	case "enum":
		rows, err := n.list("ENUM " + ups + " " + name)
		if err != nil {
			return s, err
		}
		for _, r := range rows {
			if len(r) >= 4 {
				s.Options = append(s.Options, r[3])
			}
		}
	case "range":
		rows, err := n.list("RANGE " + ups + " " + name)
		if err != nil {
			return s, err
		}
		for _, r := range rows {
			if len(r) >= 5 {
				lo, err1 := strconv.ParseFloat(r[3], 64)
				hi, err2 := strconv.ParseFloat(r[4], 64)
				if err1 == nil && err2 == nil {
					if s.Min == nil || lo < *s.Min {
						s.Min = &lo
					}
					if s.Max == nil || hi > *s.Max {
						s.Max = &hi
					}
				}
			}
		}
	}
	return s, nil
}

// check says why a value won't do for the setting (nil when it will).
func (s UPSSetting) check(v string) error {
	if v == "" {
		return errors.New("give it a value")
	}
	switch s.Type {
	case "enum":
		if !slices.Contains(s.Options, v) {
			return fmt.Errorf("%s takes one of: %s", s.Name, strings.Join(s.Options, ", "))
		}
	case "number", "range":
		f, err := strconv.ParseFloat(v, 64)
		if err != nil {
			return fmt.Errorf("%s takes a number", s.Name)
		}
		if s.Min != nil && s.Max != nil && (f < *s.Min || f > *s.Max) {
			return fmt.Errorf("%s takes %g to %g", s.Name, *s.Min, *s.Max)
		}
	default:
		if s.MaxLen > 0 && len(v) > s.MaxLen {
			return fmt.Errorf("%s takes at most %d characters", s.Name, s.MaxLen)
		}
		if strings.ContainsFunc(v, func(r rune) bool { return r < ' ' }) {
			return fmt.Errorf("%s can't contain control characters", s.Name)
		}
	}
	return nil
}

// reachable is the UPS when NUT can talk to it, or why not.
func (a *Agent) reachableUPS(ctx context.Context) (*UPS, error) {
	u := a.upsStatus(ctx)
	switch {
	case u == nil:
		return nil, refuse("NUT isn't set up on this server.")
	case u.Error != "":
		return nil, refuse("%s", u.Error)
	}
	return u, nil
}

// loggedIn is a connection to upsd as Homestack's NUT user.
func (a *Agent) loggedIn(ctx context.Context) (*nutClient, error) {
	pw := a.nutPassword()
	if pw == "" {
		return nil, refuse("Homestack's NUT user isn't set up. Rerun deploy/debian/ups/install.sh to add it.")
	}
	n, err := a.nutDial(ctx)
	if err != nil {
		return nil, err
	}
	if err := n.login("homestack", pw); err != nil {
		n.close()
		return nil, err
	}
	return n, nil
}

func (a *Agent) upsSet(ctx context.Context, name, value string) error {
	if !slices.Contains(upsSettable, name) {
		return refuse("Homestack doesn't change %s.", name)
	}
	u, err := a.reachableUPS(ctx)
	if err != nil {
		return err
	}
	n, err := a.loggedIn(ctx)
	if err != nil {
		return err
	}
	defer n.close()
	s, err := n.setting(u.Name, name)
	if err != nil {
		return err
	}
	value = strings.TrimSpace(value)
	if err := s.check(value); err != nil {
		return refuse("That won't do: %s.", err.Error())
	}
	if value == s.Value {
		return nil
	}
	if err := n.tracked(fmt.Sprintf("SET VAR %s %s %s", u.Name, name, nutQuote(value))); err != nil {
		return err
	}
	a.ups.note("info", fmt.Sprintf("Changed %s from %s to %s.", name, s.Value, value))
	return nil
}

func (a *Agent) upsCommand(ctx context.Context, name string) error {
	if !slices.Contains(upsCommands, name) {
		return refuse("Homestack doesn't run %s.", name)
	}
	u, err := a.reachableUPS(ctx)
	if err != nil {
		return err
	}
	n, err := a.loggedIn(ctx)
	if err != nil {
		return err
	}
	defer n.close()
	rows, err := n.list("CMD " + u.Name)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(rows, func(r []string) bool { return len(r) >= 3 && r[2] == name }) {
		return refuse("The UPS doesn't have %s.", name)
	}
	if err := n.tracked(fmt.Sprintf("INSTCMD %s %s", u.Name, name)); err != nil {
		return err
	}
	a.ups.note("info", upsCommandDone[name])
	return nil
}

// ---------- Homestack's shutdown settings ----------

// The files deploy/debian/ups/install.sh writes from the settings.
// (upsDefaults, the settings file, is in backup.go.)
const (
	nutUPSConf = "/etc/nut/ups.conf"
	nutSched   = "/etc/nut/upssched.conf"
)

var (
	reShutdownAfter = regexp.MustCompile(`(?m)^(UPS_SHUTDOWN_AFTER=)["']?\d+["']?`)
	reLowCharge     = regexp.MustCompile(`(?m)^(UPS_LOW_CHARGE=)["']?\d+["']?`)
	reLowRuntime    = regexp.MustCompile(`(?m)^(UPS_LOW_RUNTIME=)["']?\d+["']?`)
	reOverCharge    = regexp.MustCompile(`(?m)^(\s*override\.battery\.charge\.low\s*=\s*)\S+`)
	reOverRuntime   = regexp.MustCompile(`(?m)^(\s*override\.battery\.runtime\.low\s*=\s*)\S+`)
	reOnbattTimer   = regexp.MustCompile(`(?m)^(AT\s+ONBATT\s+\*\s+START-TIMER\s+onbatt-shutdown\s+)\d+`)
)

func (a *Agent) upsShutdown() *UPSShutdown {
	text := readText(a.sys(upsDefaults))
	if text == "" {
		return nil
	}
	num := func(re *regexp.Regexp) int {
		if m := re.FindString(text); m != "" {
			return atoi(strings.Trim(m[strings.Index(m, "=")+1:], `"'`))
		}
		return 0
	}
	s := &UPSShutdown{After: num(reShutdownAfter), LowCharge: num(reLowCharge), LowRuntime: num(reLowRuntime)}
	files := [3]string{text, readText(a.sys(nutUPSConf)), readText(a.sys(nutSched))}
	if _, err := shutdownEdits(files, s.After, s.LowCharge, s.LowRuntime); err != nil {
		s.Why = err.Error()
	}
	return s
}

// shutdownEdits puts the settings into the three files' text: the settings
// file, ups.conf's overrides (when the battery counts as low) and
// upssched.conf's on-battery timer. A line that isn't there is an error:
// those files aren't the ones install.sh wrote, so they're left alone.
func shutdownEdits(files [3]string, after, lowCharge, lowRuntime int) ([3]string, error) {
	type edit struct {
		file int
		re   *regexp.Regexp
		v    int
		what string
	}
	edits := []edit{
		{0, reShutdownAfter, after, upsDefaults + " has no UPS_SHUTDOWN_AFTER"},
		{0, reLowCharge, lowCharge, upsDefaults + " has no UPS_LOW_CHARGE"},
		{0, reLowRuntime, lowRuntime, upsDefaults + " has no UPS_LOW_RUNTIME"},
		{1, reOverCharge, lowCharge, nutUPSConf + " has no override.battery.charge.low line"},
		{1, reOverRuntime, lowRuntime, nutUPSConf + " has no override.battery.runtime.low line"},
		{2, reOnbattTimer, after, nutSched + " has no on-battery shutdown timer (AT ONBATT * START-TIMER onbatt-shutdown)"},
	}
	out := files
	for _, e := range edits {
		if !e.re.MatchString(out[e.file]) {
			return files, fmt.Errorf("%s, so Homestack doesn't change them: rerun deploy/debian/ups/install.sh to set them up", e.what)
		}
		out[e.file] = e.re.ReplaceAllString(out[e.file], "${1}"+strconv.Itoa(e.v))
	}
	return out, nil
}

// upsApplyShutdown changes Homestack's shutdown settings and NUT's files
// to match, restarts NUT and checks it came back with them. If it doesn't,
// every file goes back as it was, and NUT is restarted again. What can be
// refused is, straight away; the restart runs on after the request (it
// can take a minute), and the page shows it and how it went.
func (a *Agent) upsApplyShutdown(ctx context.Context, after, lowCharge, lowRuntime int) error {
	switch {
	case after < 60 || after > 3600:
		return refuse("Shut down after 1 to 60 minutes on battery.")
	case lowCharge < 10 || lowCharge > 90:
		return refuse("The low battery level is 10%% to 90%%.")
	case lowRuntime < 60 || lowRuntime > 3600:
		return refuse("The low runtime is 1 to 60 minutes.")
	}
	u, err := a.reachableUPS(ctx)
	if err != nil {
		return err
	}
	if u.OnBattery {
		return refuse("The UPS is on battery. Change this once power is back: NUT restarts to take it, and mustn't miss a shutdown meanwhile.")
	}
	paths := [3]string{upsDefaults, nutUPSConf, nutSched}
	var old [3]string
	for i, p := range paths {
		b, err := os.ReadFile(a.sys(p))
		if err != nil {
			return refuse("Can't read %s: %v", p, err)
		}
		old[i] = string(b)
	}
	updated, err := shutdownEdits(old, after, lowCharge, lowRuntime)
	if err != nil {
		return refuse("%s.", err.Error())
	}
	if updated == old {
		return nil
	}
	a.ups.mu.Lock()
	if a.ups.applying {
		a.ups.mu.Unlock()
		return refuse("The last change is still being applied.")
	}
	a.ups.applying, a.ups.applyErr = true, ""
	a.ups.mu.Unlock()
	// From here it finishes (or puts everything back) whatever the page
	// that asked does.
	go func() {
		err := a.applyShutdownFiles(context.WithoutCancel(ctx), u.Name, paths, old, updated, lowCharge)
		a.ups.mu.Lock()
		a.ups.applying = false
		if err != nil {
			a.ups.applyErr = err.Error()
		}
		a.ups.mu.Unlock()
		if err != nil {
			a.ups.note("error", "Shutdown settings weren't changed: "+err.Error()+".")
		} else {
			a.ups.note("info", fmt.Sprintf("Shutdown settings changed: after %d min on battery, or at %d%% battery or %d min left.", after/60, lowCharge, lowRuntime/60))
		}
	}()
	return nil
}

func (a *Agent) applyShutdownFiles(ctx context.Context, ups string, paths, old, updated [3]string, lowCharge int) error {
	put := func(texts [3]string) error {
		for i, p := range paths {
			if err := rewriteInPlace(a.sys(p), texts[i]); err != nil {
				return fmt.Errorf("writing %s: %w", p, err)
			}
		}
		return nil
	}
	for i, p := range paths { // a copy of each as it was, for by hand
		_ = os.WriteFile(filepath.Join(a.opt.StateDir, "ups-before-"+filepath.Base(p)), []byte(old[i]), 0o600)
	}
	err := put(updated)
	if err == nil {
		err = a.restartNUT(ctx)
	}
	if err == nil {
		err = a.waitNUT(ctx, ups, strconv.Itoa(lowCharge))
	}
	if err != nil {
		_ = put(old)
		_ = a.restartNUT(ctx)
		return fmt.Errorf("NUT didn't come back with them (%v), so everything is back as it was", err)
	}
	return nil
}

// rewriteInPlace replaces a file's contents, keeping its owner and mode
// (NUT's files are root:nut 640, which a new file wouldn't be).
func rewriteInPlace(p, text string) error {
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_TRUNC, 0)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(text); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func (a *Agent) restartNUT(ctx context.Context) error {
	if out, err := a.cmd(ctx, 90*time.Second, "systemctl", "restart", "nut-driver.target", "nut-server.service"); err != nil {
		return fmt.Errorf("restarting NUT: %s", strings.TrimSpace(out))
	}
	if out, err := a.cmd(ctx, 60*time.Second, "systemctl", "restart", "nut-monitor.service"); err != nil {
		return fmt.Errorf("restarting upsmon: %s", strings.TrimSpace(out))
	}
	return nil
}

// waitNUT waits for upsd to report the UPS again, with the new low battery
// level in force.
var nutWait = 45 * time.Second

func (a *Agent) waitNUT(ctx context.Context, ups, lowCharge string) error {
	end := time.Now().Add(nutWait)
	last := "it didn't answer"
	for time.Now().Before(end) {
		if n, err := a.nutDial(ctx); err == nil {
			f, err := n.get("VAR " + ups + " battery.charge.low")
			n.close()
			switch {
			case err == nil && len(f) > 0 && f[0] == lowCharge:
				return nil
			case err == nil && len(f) > 0:
				last = "battery.charge.low is still " + f[0]
			case err != nil:
				last = err.Error()
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
	return errors.New(last)
}

// ---------- The battery's date ----------

// Many UPSes don't keep when their battery was put in (CyberPower's report
// their maker's name instead), so Homestack keeps it, in the settings file.
var reBatteryDate = regexp.MustCompile(`(?m)^UPS_BATTERY_DATE=.*$`)

func (a *Agent) upsBatteryDate() string {
	m := reBatteryDate.FindString(readText(a.sys(upsDefaults)))
	d := strings.Trim(strings.TrimPrefix(m, "UPS_BATTERY_DATE="), `"' `)
	if _, err := time.Parse(time.DateOnly, d); err != nil {
		return ""
	}
	return d
}

// upsSetBatteryDate sets the date (YYYY-MM-DD), or clears it ("").
func (a *Agent) upsSetBatteryDate(date string) error {
	date = strings.TrimSpace(date)
	if date != "" {
		t, err := time.Parse(time.DateOnly, date)
		switch {
		case err != nil:
			return refuse("Give the date as YYYY-MM-DD.")
		case t.After(time.Now()), t.Year() < 2000:
			return refuse("%s can't be when the battery was put in.", date)
		}
	}
	a.ups.mu.Lock()
	applying := a.ups.applying
	a.ups.mu.Unlock()
	if applying { // that rewrites the same file
		return refuse("The shutdown settings are being applied. Try again in a minute.")
	}
	p := a.sys(upsDefaults)
	b, err := os.ReadFile(p)
	if err != nil {
		return refuse("%s isn't there: set the UPS up with deploy/debian/ups/install.sh first.", upsDefaults)
	}
	text, line := string(b), "UPS_BATTERY_DATE="+date
	if reBatteryDate.MatchString(text) {
		text = reBatteryDate.ReplaceAllLiteralString(text, line)
	} else {
		if text != "" && !strings.HasSuffix(text, "\n") {
			text += "\n"
		}
		text += "\n# When the battery was put in (YYYY-MM-DD), for its age on Homestack's UPS page.\n" + line + "\n"
	}
	if err := rewriteInPlace(p, text); err != nil {
		return err
	}
	if date == "" {
		a.ups.note("info", "Cleared the battery's date.")
	} else {
		a.ups.note("info", "Set the battery's date: put in on "+date+".")
	}
	return nil
}

// ---------- API ----------

type upsReq struct {
	Action     string `json:"action"` // set, command, shutdown
	Name       string `json:"name"`
	Value      string `json:"value"`
	After      int    `json:"after"`
	LowCharge  int    `json:"lowCharge"`
	LowRuntime int    `json:"lowRuntime"`
}

func (a *Agent) getUPS(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, a.upsView(r.Context()))
}

func (a *Agent) postUPS(w http.ResponseWriter, r *http.Request) {
	var req upsReq
	if err := readBody(r, &req); err != nil {
		writeErr(w, 400, "bad request")
		return
	}
	ctx := r.Context()
	var err error
	switch req.Action {
	case "set":
		err = a.upsSet(ctx, req.Name, req.Value)
	case "command":
		err = a.upsCommand(ctx, req.Name)
	case "battery-date":
		err = a.upsSetBatteryDate(req.Value)
	case "shutdown":
		err = a.upsApplyShutdown(ctx, req.After, req.LowCharge, req.LowRuntime)
	default:
		err = refuse("Unknown action.")
	}
	if err != nil {
		var ne nutErr
		if rf, ok := errors.AsType[refusal](err); ok {
			writeErr(w, 409, rf.msg)
		} else if errors.As(err, &ne) {
			writeErr(w, 409, ne.Error())
		} else {
			writeErr(w, 500, err.Error())
		}
		return
	}
	writeJSON(w, 200, a.upsView(ctx))
}
