package q1usbnet

import (
	"testing"
	"time"
)

// device is a model of the Q1: the KVM takes its share after the traffic.
func simulate(g *governor, steps int, kvm, perMbit float64, wanted float64) (rate, idle float64) {
	for range steps {
		used := min(g.rate, wanted)
		idle = max(0, 1-kvm-used/1e6*perMbit)
		g.step(idle, used)
	}
	return min(g.rate, wanted), idle
}

func TestGovernorLeavesTimeForTheKVM(t *testing.T) {
	const perMbit = 0.017
	g := newGovernor()
	quiet, idle := simulate(g, 60, 0.05, perMbit, 90e6)
	if quiet < 35e6 || idle < idleLow {
		t.Errorf("without the KVM %.0f Mbit/s, idle %.2f", quiet/1e6, idle)
	}
	// Someone opens the KVM during the transfer.
	busy, idle := simulate(g, 6, 0.4, perMbit, 90e6) // 3 seconds
	if busy > quiet*0.8 || idle < idleLow {
		t.Errorf("with the KVM %.0f Mbit/s, idle %.2f", busy/1e6, idle)
	}
	// The picture needs everything: the network stays usable, but only just.
	if least, _ := simulate(g, 40, 0.97, perMbit, 90e6); least != minRate {
		t.Errorf("least rate %.1f Mbit/s", least/1e6)
	}
	if again, idle := simulate(g, 60, 0.3, perMbit, 90e6); again < 20e6 || idle < idleLow {
		t.Errorf("no recovery: %.0f Mbit/s, idle %.2f", again/1e6, idle)
	}
}

func TestGovernorStartsATransferSlowly(t *testing.T) {
	g := newGovernor()
	simulate(g, 60, 0.05, 0.017, 90e6)
	simulate(g, 20, 0.05, 0.017, 0)
	if g.rate != startRate {
		t.Errorf("rate %.0f Mbit/s after a pause", g.rate/1e6)
	}
}

func TestProcessorLoad(t *testing.T) {
	before := parseLoad("cpu  100 0 50 800 50 10 5 0 7 0\ncpu0 1 1 1 1\n", time.Time{})
	after := parseLoad("cpu  130 0 60 840 60 20 5 0 9 0\n", time.Time{})
	if before.total != 1015 || before.idle != 850 {
		t.Errorf("%+v", before)
	}
	if idle := after.idleSince(before); idle != 0.5 {
		t.Errorf("idle %.2f", idle)
	}
	if idle := before.idleSince(before); idle != 1 {
		t.Errorf("idle %.2f without time", idle)
	}
}
