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
	// defaultLimit ends a network with the default password after the first setup.
	defaultLimit = 30 * time.Minute
	// retryAfter delays another start after a failure.
	retryAfter = time.Minute
)

// DefaultPassword protects the network of a device nobody has set up yet. It is
// public, so that network uses only WPA3: unlike WPA2, it keeps the traffic
// secret from others who know the password.
const DefaultPassword = "jetkvm-q1"

// Config is what the owner chose. Claimed means the first setup is complete.
type Config struct {
	Enabled bool
	PSK     string
	Claimed bool
}

// mayStart: only a device nobody has set up yet uses the default password.
func (c Config) mayStart() bool { return c.Enabled && (c.PSK != "" || !c.Claimed) }

type policy struct {
	offlineSince time.Time
	onlineSince  time.Time
	claimedSince time.Time
	retryAt      time.Time
}

// next reports whether the access point has to run. byDefault tells that the
// running one uses the default password.
func (p *policy) next(now time.Time, online bool, c Config, active, byDefault bool) bool {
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
	// The owner still needs this network after the first setup, to choose Wi-Fi.
	if byDefault && c.Claimed {
		if p.claimedSince.IsZero() {
			p.claimedSince = now
		}
		return now.Sub(p.claimedSince) < defaultLimit
	}
	return true
}
