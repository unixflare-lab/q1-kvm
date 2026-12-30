package q1ap

import (
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
)

const (
	keepPath = "/q1-keep-connection"
	wifiPath = "/q1-wifi"
)

// Phones and computers fetch these to look for internet access. Without the
// expected answer they show a sign-in page, and later leave the network.
var probeAnswers = map[string]struct {
	status int
	body   string
}{
	"/hotspot-detect.html":       {200, "<HTML><HEAD><TITLE>Success</TITLE></HEAD><BODY>Success</BODY></HTML>"},
	"/library/test/success.html": {200, "<HTML><HEAD><TITLE>Success</TITLE></HEAD><BODY>Success</BODY></HTML>"},
	"/generate_204":              {204, ""},
	"/gen_204":                   {204, ""},
	"/connecttest.txt":           {200, "Microsoft Connect Test"},
	"/ncsi.txt":                  {200, "Microsoft NCSI"},
	"/success.txt":               {200, "success\n"},
	"/canonical.html":            {200, `<meta http-equiv="refresh" content="0;url=https://support.mozilla.org/kb/captive-portal"/>`},
}

// Network is one entry of the list on the sign-in page.
type Network struct {
	SSID   string
	Secure bool
	Saved  bool
}

// Wifi is the station the sign-in page configures.
type Wifi interface {
	Scan() (networks []Network, scanning bool, err error)
	// Provision joins and saves a network, and returns the new address of the Q1.
	Provision(ssid, password string) (string, error)
}

type joinState int

const (
	joinIdle joinState = iota
	joinRunning
	joinFailed
	joinDone
)

// portal is the sign-in page a phone opens on the access point.
type portal struct {
	wifi  Wifi
	token string

	mu      sync.Mutex
	kept    map[netip.Addr]bool
	state   joinState
	ssid    string
	address string
	invalid bool
}

func newPortal(wifi Wifi) *portal {
	return &portal{wifi: wifi, token: rand.Text(), kept: map[netip.Addr]bool{}}
}

// NewTestHandler returns the sign-in page of a protected network for tests of
// the web server around it.
func NewTestHandler(wifi Wifi) func(http.ResponseWriter, *http.Request) bool {
	p := newPortal(wifi)
	return func(w http.ResponseWriter, r *http.Request) bool { return p.serve(w, r, false) }
}

func (p *portal) reset() {
	p.mu.Lock()
	defer p.mu.Unlock()
	clear(p.kept)
	if p.state != joinRunning {
		p.state, p.ssid, p.address = joinIdle, "", ""
	}
}

func (p *portal) isKept(client netip.Addr) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.kept[client]
}

func (p *portal) keep(client netip.Addr) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.kept) < poolSize {
		p.kept[client] = true
	}
}

// ErrInput marks a network name or password that cannot work.
var ErrInput = errors.New("invalid network name or password")

func (p *portal) join(ssid, password string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.state == joinRunning {
		return
	}
	p.state, p.ssid, p.address, p.invalid = joinRunning, ssid, "", false
	go func() {
		address, err := p.wifi.Provision(ssid, password)
		p.mu.Lock()
		defer p.mu.Unlock()
		if err != nil {
			logger.Warn().Err(err).Msg("Wi-Fi setup from the sign-in page failed")
			p.state, p.invalid = joinFailed, errors.Is(err, ErrInput)
			return
		}
		logger.Info().Msg("Wi-Fi set up from the sign-in page")
		p.state, p.address = joinDone, address
	}()
}

// toAccessPoint reports whether the request came in over the access point.
func toAccessPoint(r *http.Request) bool {
	local, ok := r.Context().Value(http.LocalAddrContextKey).(*net.TCPAddr)
	return ok && local.AddrPort().Addr().Unmap() == Address
}

// foreignHost reports whether the request was meant for some other server and
// came here only because the access point resolves every name to the Q1.
func foreignHost(r *http.Request) bool {
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return host != Address.String() && !strings.HasSuffix(strings.ToLower(strings.TrimSuffix(host, ".")), ".local")
}

// serve handles the sign-in page. It reports false for everything else, which
// the normal server answers. A set up Q1 may still run the network with the
// default password for a while. Everyone knows that password, so noForm sends
// the owner to the KVM page, which asks for theirs.
func (p *portal) serve(w http.ResponseWriter, r *http.Request, noForm bool) bool {
	if !toAccessPoint(r) {
		return false
	}
	foreign := foreignHost(r)
	if !foreign && r.URL.Path != keepPath && r.URL.Path != wifiPath {
		return false
	}
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	client := peer.Addr().Unmap()
	w.Header().Set("Cache-Control", "no-store")
	if answer, ok := probeAnswers[r.URL.Path]; ok && foreign && p.isKept(client) {
		w.WriteHeader(answer.status)
		_, _ = w.Write([]byte(answer.body))
		return true
	}
	view := pageView{NoForm: noForm, URL: "http://" + Address.String() + "/", KeepPath: keepPath, WifiPath: wifiPath, Token: p.token}
	if !foreign && r.URL.Path == keepPath {
		p.keep(client)
		view.Kept = true
	} else if !noForm {
		if r.Method == http.MethodPost && !foreign && r.URL.Path == wifiPath {
			p.post(w, r)
			return true
		}
		p.fill(&view, r.URL.Query().Has("again"))
		if view.Done {
			p.keep(client)
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// The router presets 404 for an unknown path, and phones ignore such a page.
	w.WriteHeader(http.StatusOK)
	view.render(w, r)
	return true
}

func (p *portal) post(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	// The origin cannot tell a foreign site apart: a phone shows the form under
	// the address of its connectivity check. The token proves the form is ours.
	if subtle.ConstantTimeCompare([]byte(r.PostForm.Get("token")), []byte(p.token)) != 1 {
		http.Redirect(w, r, wifiPath, http.StatusSeeOther)
		return
	}
	ssid := r.PostForm.Get("other")
	if ssid == "" {
		ssid = r.PostForm.Get("ssid")
	}
	if ssid != "" {
		p.join(ssid, r.PostForm.Get("password"))
	}
	http.Redirect(w, r, wifiPath, http.StatusSeeOther)
}

func (p *portal) fill(view *pageView, again bool) {
	p.mu.Lock()
	state := p.state
	view.SSID, view.Address, view.Invalid = p.ssid, p.address, p.invalid
	p.mu.Unlock()
	switch {
	case state == joinRunning:
		view.Joining, view.Refresh = true, 2
		return
	case state == joinDone && !again:
		view.Done = true
		return
	case state == joinFailed:
		view.Failed = true
	}
	networks, scanning, err := p.wifi.Scan()
	if err != nil {
		logger.Warn().Err(err).Msg("Wi-Fi scan for the sign-in page failed")
	}
	view.Networks = networks
	// Reload only an empty list: a reload would clear what the user typed.
	if len(networks) == 0 && (scanning || err != nil) {
		view.Refresh = 3
	}
}
