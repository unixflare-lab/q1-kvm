//go:build linux

package q1ap

import (
	"context"
	"net/http"
	"os"
	"sync"
	"time"
)

// Manager starts and stops the access point as networks come and go.
type Manager struct {
	ssid     func() string
	config   func() Config
	onChange func()
	portal   *portal

	mu        sync.Mutex
	active    bool
	byDefault bool
	wake      chan struct{}
}

// New creates a manager. onChange runs after the access point starts or stops.
func New(ssid func() string, config func() Config, wifi Wifi, onChange func()) *Manager {
	return &Manager{ssid: ssid, config: config, onChange: onChange, portal: newPortal(wifi), wake: make(chan struct{}, 1)}
}

// Active reports whether the network is on the air, and whether it uses the
// default password.
func (m *Manager) Active() (active, byDefault bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.active, m.byDefault
}

// Refresh applies a changed configuration without delay.
func (m *Manager) Refresh() {
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

// ServeCaptive answers requests that belong to the sign-in page of a phone.
func (m *Manager) ServeCaptive(w http.ResponseWriter, r *http.Request) bool {
	active, byDefault := m.Active()
	return active && m.portal.serve(w, r, byDefault && m.config().Claimed)
}

func (m *Manager) set(active, byDefault bool) {
	m.mu.Lock()
	m.active, m.byDefault = active, byDefault
	m.mu.Unlock()
	m.portal.reset()
	m.onChange()
}

func (m *Manager) Run(ctx context.Context) {
	_ = os.Remove(marker)
	if err := removeInterface(); err != nil { // left by a crashed process
		logger.Warn().Err(err).Msg("failed to remove an old access point")
	}
	var (
		p   policy
		ap  *running
		now = time.NewTicker(2 * time.Second)
	)
	defer now.Stop()
	end := func(reason string) {
		ap.stop()
		ap = nil
		m.set(false, false)
		logger.Info().Str("reason", reason).Msg("access point stopped")
	}
	for {
		select {
		case <-ctx.Done():
			if ap != nil {
				end("shutdown")
			}
			return
		case <-now.C:
		case <-m.wake:
		}
		c := m.config()
		want := p.next(time.Now(), online(), c, ap != nil, ap != nil && ap.byDefault)
		switch {
		case ap != nil && ap.failed():
			p.retryAt = time.Now().Add(retryAfter)
			end("failure")
		case ap != nil && !want:
			end("not needed")
		case ap == nil && want:
			next, err := start(ctx, m.ssid(), c.PSK)
			if err != nil {
				p.retryAt = time.Now().Add(retryAfter)
				logger.Warn().Err(err).Msg("access point failed to start")
				continue
			}
			ap = next
			m.set(true, ap.byDefault)
			logger.Info().Bool("default_password", ap.byDefault).Msg("access point started")
		}
	}
}
