// Package q1ap runs the Q1's own Wi-Fi network while no other network reaches
// the device.
package q1ap

import (
	"time"

	"github.com/jetkvm/kvm/internal/logging"
)

var logger = logging.GetSubsystemLogger("q1ap")

const (
	// startAfter gives Ethernet and the saved Wi-Fi networks time to connect.
	startAfter = 2 * time.Minute
	// stopAfter lets a client on the access point see the new address first.
	stopAfter = time.Minute
	// openLimit ends an open network that outlives the first setup.
	openLimit = 30 * time.Minute
	// retryAfter delays another start after a failure.
	retryAfter = time.Minute
)

// Config is what the owner chose. Claimed means the first setup is complete.
type Config struct {
	Enabled bool
	PSK     string
	Claimed bool
}

// mayStart: only a device nobody has set up yet opens a network without a password.
func (c Config) mayStart() bool { return c.Enabled && (c.PSK != "" || !c.Claimed) }

type policy struct {
	offlineSince time.Time
	onlineSince  time.Time
	claimedSince time.Time
	retryAt      time.Time
}

// next reports whether the access point has to run. open tells that the running
// one has no password.
func (p *policy) next(now time.Time, online bool, c Config, active, open bool) bool {
	if online {
		p.offlineSince = time.Time{}
		if p.onlineSince.IsZero() {
			p.onlineSince = now
		}
	} else {
		p.onlineSince = time.Time{}
		if p.offlineSince.IsZero() {
			p.offlineSince = now
		}
	}
	if !active {
		p.claimedSince = time.Time{}
		return c.mayStart() && !online && now.Sub(p.offlineSince) >= startAfter && !now.Before(p.retryAt)
	}
	if !c.Enabled || (online && now.Sub(p.onlineSince) >= stopAfter) {
		return false
	}
	// The owner still needs the open network after the first setup, to choose Wi-Fi.
	if open && c.Claimed {
		if p.claimedSince.IsZero() {
			p.claimedSince = now
		}
		return now.Sub(p.claimedSince) < openLimit
	}
	return true
}
