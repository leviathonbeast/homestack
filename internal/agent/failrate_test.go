package agent

import (
	"math"
	"testing"
)

// The tables are SnapRAID 15.2's, unchanged.
func TestFailRateTables(t *testing.T) {
	want := map[int]float64{5: 79.514, 187: 613.9895, 188: 221.4031, 197: 763.2178, 198: 809.1139}
	for id, sum := range want {
		got := 0.0
		for _, v := range smartFailRate[id] {
			got += v
		}
		if math.Abs(got-sum) > 1e-6 {
			t.Errorf("table %d sums to %.4f, SnapRAID's to %.4f", id, got, sum)
		}
	}
}

func near(got, want, rel float64) bool {
	return math.Abs(got-want) <= rel*math.Abs(want)
}

// The figures snapraid -v smart (15.2) printed and logged for these disks,
// read through a stand-in smartctl (scratchpad test: loop devices).
func TestDiskFailRateMatchesSnapRAID(t *testing.T) {
	cases := []struct {
		name  string
		model string
		raw   map[int]uint64
		rate  float64 // SnapRAID's attr:…:afr
		by    int
	}{
		{"healthy", "WDC WD80EFAX-68KNBN0", map[int]uint64{5: 0, 187: 0, 188: 0, 197: 0, 198: 0}, 0.04745, 187},
		{"8 reallocated", "WDC WD80EFAX-68KNBN0", map[int]uint64{5: 8, 197: 0, 198: 0}, 1.58288, 5},
		{"Seagate: 188 not counted", "ST8000VN004-2M2101", map[int]uint64{5: 0, 187: 0, 188: 3, 197: 1, 198: 0}, 3.61593, 197},
		{"187's low 16 bits", "WDC WD80EFBX-68AZZN0", map[int]uint64{5: 0, 187: 65537, 197: 0, 198: 0}, 1.56585, 187},
		{"the worst, past the table's end", "HGST HUH728080ALE600", map[int]uint64{5: 300, 197: 2, 198: 40}, 23.4087, 198},
	}
	sum := 0.0
	for _, c := range cases {
		rate, by, ok := diskFailRate(c.raw, c.model, true)
		if !ok || !near(rate, c.rate, 1e-5) || by != c.by {
			t.Errorf("%s: %v %d %v, SnapRAID %v %d", c.name, rate, by, ok, c.rate, c.by)
		}
		sum += rate
	}
	if !near(sum, 30.2208, 1e-5) {
		t.Errorf("array rate %v, SnapRAID 30.2208", sum)
	}
	// SnapRAID's table for these 5 disks: parity 1-4 within a week.
	for parity, want := range map[int]float64{1: 1, 2: 0.9923, 3: 0.6769, 4: 0.1227} {
		if got, ok := lossChance(sum, 365.0/7, 5, parity); !ok || math.Abs(got-want) > 0.00005 {
			t.Errorf("parity %d: %v, SnapRAID %v", parity, got, want)
		}
	}
	if _, ok := lossChance(sum, 365.0/7, 5, 5); ok {
		t.Error("parity covering every disk: SnapRAID gives no figure")
	}

	if _, _, ok := diskFailRate(map[int]uint64{5: 0}, "Samsung SSD 870", false); ok {
		t.Error("an SSD has no estimate")
	}
	if _, _, ok := diskFailRate(map[int]uint64{9: 1000, 194: 30}, "WDC", true); ok {
		t.Error("none of the attributes: no estimate")
	}
}

// Five healthy disks, 2 parity: SnapRAID's figures (21%, and its table).
func TestArrayRiskMatchesSnapRAID(t *testing.T) {
	healthy := 365.0 / 30 * smartRate187[0]
	slots := []slotRate{{"Parity 1", &healthy}, {"Parity 2", &healthy}, {"Disk 1", &healthy}, {"Disk 2", &healthy}, {"Disk 3", &healthy}}
	r := arrayRisk(slots, 2, 3)
	if !near(r.AnyFail, 0.211206, 1e-5) || r.Disks != 5 || len(r.Unknown) != 0 {
		t.Fatalf("%+v", r)
	}
	// printp shows two significant digits.
	if !near(*r.LossWeek, 0.0000024, 0.03) || !near(*r.LossMonth, 0.000043, 0.03) {
		t.Errorf("2 parity: week %v month %v, SnapRAID 0.00024%% and 0.0043%%", *r.LossWeek, *r.LossMonth)
	}
	for parity, want := range map[int][2]float64{1: {0.00086, 0.0037}, 3: {0.0000000043, 0.00000034}, 4: {0.0000000000039, 0.0000000013}} {
		w, _ := lossChance(5*healthy, 365.0/7, 5, parity)
		m, _ := lossChance(5*healthy, 365.0/30, 5, parity)
		if !near(w, want[0], 0.03) || !near(m, want[1], 0.03) {
			t.Errorf("parity %d: %v %v, SnapRAID %v %v", parity, w, m, want[0], want[1])
		}
	}

	// A disk without an estimate counts as never failing, and is named.
	r = arrayRisk([]slotRate{{"Parity 1", &healthy}, {"Disk 1", nil}, {"Disk 2", &healthy}}, 1, 2)
	if len(r.Unknown) != 1 || r.Unknown[0] != "Disk 1" || !near(r.AnyFail, failChance(2*healthy), 1e-9) {
		t.Errorf("%+v", r)
	}
}

func TestRawCount(t *testing.T) {
	for text, want := range map[string]uint64{"0": 0, "8": 8, "513 (Average 516)": 513, "27 (Min/Max 16/60)": 27, " 12": 12} {
		if got := rawCount(text, 999); got != want {
			t.Errorf("%q: %d", text, got)
		}
	}
	if rawCount("", 42) != 42 || rawCount("-", 7) != 7 || rawCount("", -1) != 0 {
		t.Error("no number in the text: the value")
	}
}
