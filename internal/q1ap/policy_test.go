package q1ap

import (
	"testing"
	"time"
)

func TestPolicy(t *testing.T) {
	start := time.Unix(1000, 0)
	at := func(d time.Duration) time.Time { return start.Add(d) }
	secured := Config{Enabled: true, PSK: "x", Claimed: true}
	fresh := Config{Enabled: true}

	p := &policy{}
	if p.next(start, false, secured, false, false) || p.next(at(startAfter-time.Second), false, secured, false, false) {
		t.Fatal("started before the networks had time to connect")
	}
	if !p.next(at(startAfter), false, secured, false, false) {
		t.Fatal("did not start offline")
	}
	if !p.next(at(24*time.Hour), false, secured, true, false) {
		t.Fatal("a protected network stopped while offline")
	}
	if !p.next(at(25*time.Hour), true, secured, true, false) || p.next(at(25*time.Hour+stopAfter), true, secured, true, false) {
		t.Fatal("wrong stop after a network appeared")
	}
	if p.next(at(26*time.Hour), false, secured, false, false) {
		t.Fatal("a short outage started it")
	}

	for name, c := range map[string]Config{"disabled": {PSK: "x", Claimed: true}, "claimed without a password": {Enabled: true, Claimed: true}} {
		p = &policy{}
		p.next(start, false, c, false, false)
		if p.next(at(time.Hour), false, c, false, false) {
			t.Fatalf("started: %s", name)
		}
	}

	p = &policy{}
	p.next(start, false, fresh, false, false)
	if !p.next(at(startAfter), false, fresh, false, false) {
		t.Fatal("new device did not open its network")
	}
	claimed := Config{Enabled: true, Claimed: true}
	if !p.next(at(time.Hour), false, claimed, true, true) || !p.next(at(time.Hour+defaultLimit-time.Second), false, claimed, true, true) {
		t.Fatal("the owner lost the network during the first setup")
	}
	if p.next(at(time.Hour+defaultLimit), false, claimed, true, true) {
		t.Fatal("the default password stayed after the setup")
	}

	p = &policy{retryAt: at(time.Hour)}
	p.next(start, false, secured, false, false)
	if p.next(at(59*time.Minute), false, secured, false, false) || !p.next(at(time.Hour), false, secured, false, false) {
		t.Fatal("wrong retry delay")
	}
}
