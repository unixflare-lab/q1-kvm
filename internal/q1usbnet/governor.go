package q1usbnet

import (
	"strconv"
	"strings"
	"time"
)

// The Q1 has one processor core. Passing data on takes 1.4 to 1.7 percent of it
// per Mbit/s, ahead of the picture and the control of the computer, which then
// stop. The governor therefore keeps a part of the processor idle: it lowers
// the rate when the KVM needs more and raises it when there is time left.
const (
	minRate = 3e6 // bits per second
	maxRate = 100e6
	// startRate applies when a transfer begins.
	startRate = 10e6

	idleLow  = 0.12 // below: slow down
	idleNone = 0.04 // below: slow down fast
	idleHigh = 0.22 // above: speed up
)

type governor struct{ rate float64 }

func newGovernor() *governor { return &governor{rate: startRate} }

// step takes the idle share of the processor and the bits per second passed
// since the last step, twice a second, and returns the rate to allow.
func (g *governor) step(idle, used float64) float64 {
	switch {
	case idle < idleNone:
		g.rate *= 0.6
	case idle < idleLow:
		g.rate *= 0.8
	case idle > idleHigh && used > g.rate*0.7:
		g.rate += 0.5e6 + g.rate*0.08
	case used < g.rate*0.3 && g.rate > startRate:
		// Little traffic: a new transfer must not begin at the old rate.
		g.rate = max(g.rate*0.8, startRate)
	case idle > idleHigh && g.rate < startRate:
		g.rate = startRate
	}
	g.rate = min(max(g.rate, minRate), maxRate)
	return g.rate
}

// processorLoad has the counters of /proc/stat.
type processorLoad struct {
	at          time.Time
	idle, total uint64
}

func parseLoad(stat string, at time.Time) processorLoad {
	load := processorLoad{at: at}
	line, _, _ := strings.Cut(stat, "\n")
	for i, field := range strings.Fields(line) {
		if i == 0 || i > 8 { // "cpu", and guest time, which user time contains
			continue
		}
		value, _ := strconv.ParseUint(field, 10, 64)
		load.total += value
		if i == 4 || i == 5 { // idle, waiting for storage
			load.idle += value
		}
	}
	return load
}

func (l processorLoad) idleSince(before processorLoad) float64 {
	if l.total <= before.total || l.idle < before.idle {
		return 1
	}
	return float64(l.idle-before.idle) / float64(l.total-before.total)
}
