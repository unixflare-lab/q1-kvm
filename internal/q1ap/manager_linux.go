//go:build linux

package q1ap

import (
	"context"
	"net/http"
	"net/netip"
	"os"
	"sync"
	"time"

	"github.com/jetkvm/kvm/internal/logging"
)

var logger = logging.GetSubsystemLogger("q1ap")

// Manager starts and stops the access point as networks come and go.
type Manager struct {
	ssid     func() string
	config   func() Config
	onChange func()

	mu     sync.Mutex
	active bool
	open   bool
	kept   map[netip.Addr]bool
	wake   chan struct{}
}

// New creates a manager. onChange runs after the access point starts or stops.
func New(ssid func() string, config func() Config, onChange func()) *Manager {
	return &Manager{ssid: ssid, config: config, onChange: onChange, kept: map[netip.Addr]bool{}, wake: make(chan struct{}, 1)}
}

// Active reports whether the network is on the air, and whether it is open.
func (m *Manager) Active() (active, open bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.active, m.open
}

// Refresh applies a changed configuration without delay.
func (m *Manager) Refresh() {
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

// ServeCaptive answers requests for foreign servers on the access point.
func (m *Manager) ServeCaptive(w http.ResponseWriter, r *http.Request) bool {
	if active, _ := m.Active(); !active {
		return false
	}
	return serveCaptive(w, r, func(a netip.Addr) bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		return m.kept[a]
	}, func(a netip.Addr) {
		m.mu.Lock()
		defer m.mu.Unlock()
		if len(m.kept) < poolSize {
			m.kept[a] = true
		}
	})
}

func (m *Manager) set(active, open bool) {
	m.mu.Lock()
	m.active, m.open = active, open
	clear(m.kept)
	m.mu.Unlock()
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
		want := p.next(time.Now(), online(), c, ap != nil, ap != nil && ap.open)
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
			m.set(true, ap.open)
			logger.Info().Bool("open", ap.open).Msg("access point started")
		}
	}
}
