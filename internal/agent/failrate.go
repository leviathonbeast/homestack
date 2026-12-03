package agent

import (
	"math"
	"strings"
)

// How likely a hard disk is to fail in the next year, the way SnapRAID
// 15.2's smart command estimates it (cmdline/device.c: smart_afr and the
// functions after it), with its tables (failrate_tables.go). Worked out
// from the SMART values the disk poller reads anyway, so it never wakes a
// sleeping disk: snapraid smart runs smartctl -a on every disk, which does.

// The attributes SnapRAID's estimate uses, and how many bits of their raw
// value count: with some disks only the low 16 bits of 187 and 188 mean
// anything (Seagate's 188 is three 16-bit counters, the lowest the one that
// matters).
var failRateMask = map[int]uint64{5: 0xffffffff, 187: 0xffff, 188: 0xffff, 197: 0xffffffff, 198: 0xffffffff}

// rawCount is a raw value as SnapRAID reads it from smartctl: the first
// number of its text ("513 (Average 516)" is 513), else the value.
func rawCount(text string, value int64) uint64 {
	text = strings.TrimSpace(text)
	var n uint64
	digits := 0
	for _, c := range text {
		if c < '0' || c > '9' {
			break
		}
		n = n*10 + uint64(c-'0')
		digits++
	}
	if digits > 0 {
		return n
	}
	if value < 0 {
		return 0
	}
	return uint64(value)
}

// diskFailRate is SnapRAID's annual failure rate (the failures a year to
// expect from the disk's slot) for a hard disk with these raw SMART values,
// by attribute number. It's the worst rate any of the attributes predicts,
// not their sum: they aren't independent. by is the attribute behind it.
// ok is false for an SSD (the figures are for hard disks) or a disk that
// reports none of them.
//
// Command timeouts (188) aren't counted for Seagate disks: SnapRAID's
// users found they climb on healthy IronWolf and Archive disks too.
func diskFailRate(raw map[int]uint64, model string, rotational bool) (rate float64, by int, ok bool) {
	if !rotational {
		return 0, 0, false
	}
	for _, id := range []int{5, 187, 188, 197, 198} {
		v, has := raw[id]
		if !has || (id == 188 && strings.HasPrefix(model, "ST")) {
			continue
		}
		v &= failRateMask[id]
		r := 365.0 / 30.0 * smartFailRate[id][min(v, 255)] // the tables are per 30 days
		if !ok || r > rate {
			rate, by = r, id
		}
		ok = true
	}
	return rate, by, ok
}

// failChance is the chance of at least one failure in a year at this rate
// (failures a year), taking failures as a Poisson process.
func failChance(rate float64) float64 { return 1 - math.Exp(-rate) }

// lossChance is SnapRAID's chance of losing data in the next year: more
// disks failing, before a failed one is replaced and rebuilt, than parity
// can cover. arrayRate is the array's disks' failure rates added up, n the
// disks (parity levels plus data disks), parity the levels, and replaceRate
// how many times a year a failed disk could be replaced (365/7: within a
// week). It's the approximate mean time to data loss model (Gibson,
// "Redundant Disk Arrays", 1990). ok is false when parity covers every
// disk, where SnapRAID gives no figure.
func lossChance(arrayRate, replaceRate float64, n, parity int) (float64, bool) {
	if parity >= n || n <= 0 || parity < 0 {
		return 0, false
	}
	if arrayRate == 0 {
		return 0, true
	}
	mtbf := float64(n) / arrayRate // one disk's mean time between failures, in years
	mttr := 1 / replaceRate
	mttdl := math.Pow(mtbf, float64(parity+1)) / math.Pow(mttr, float64(parity))
	for i := range parity + 1 {
		mttdl /= float64(n - i)
	}
	return failChance(1 / mttdl), true
}

// ArrayRisk is the array's chances over the next year, as snapraid smart
// works them out.
type ArrayRisk struct {
	AnyFail   float64  `json:"anyFail"`             // that at least one of its disks fails
	LossWeek  *float64 `json:"lossWeek,omitempty"`  // of losing data, when a failed disk is replaced and rebuilt within a week
	LossMonth *float64 `json:"lossMonth,omitempty"` // … within a month
	Parity    int      `json:"parity"`
	Disks     int      `json:"disks"`   // parity levels plus data disks, as SnapRAID counts them
	Unknown   []string `json:"unknown"` // the array's disks without an estimate (SSDs, missing, not read yet), which count as never failing, as in SnapRAID
}

// slotsRisk is the array's risk from its slots: every parity disk and data
// disk counts, and the parity levels (a split level has more than one disk)
// are what protect it.
func slotsRisk(parity []ParitySlot, data []ArraySlot, disks []Disk) *ArrayRisk {
	if len(parity)+len(data) == 0 {
		return nil
	}
	rate := func(dev string) *float64 {
		for _, d := range disks {
			if dev != "" && d.Name == dev {
				return d.FailRate
			}
		}
		return nil
	}
	var slots []slotRate
	levels := map[int]bool{}
	for _, p := range parity {
		slots = append(slots, slotRate{p.Label, rate(p.DevName)})
		levels[p.Level] = true
	}
	for _, d := range data {
		slots = append(slots, slotRate{"Disk " + strings.TrimLeft(d.Pool, "abcdefghijklmnopqrstuvwxyz"), rate(d.DevName)})
	}
	return arrayRisk(slots, len(levels), len(data))
}

// slotRate is one of the array's disks and its failure rate (nil: none).
type slotRate struct {
	label string // Parity 1, Disk 3
	rate  *float64
}

// arrayRisk adds up the array's disks' failure rates, in slot order.
func arrayRisk(slots []slotRate, parity, data int) *ArrayRisk {
	r := &ArrayRisk{Parity: parity, Disks: parity + data, Unknown: []string{}}
	sum := 0.0
	for _, s := range slots {
		if s.rate == nil {
			r.Unknown = append(r.Unknown, s.label)
			continue
		}
		sum += *s.rate
	}
	r.AnyFail = failChance(sum)
	if p, ok := lossChance(sum, 365.0/7, r.Disks, parity); ok {
		r.LossWeek = &p
	}
	if p, ok := lossChance(sum, 365.0/30, r.Disks, parity); ok {
		r.LossMonth = &p
	}
	return r
}
