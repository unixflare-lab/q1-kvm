package q1ap

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"context"
	"net"
)

type fakeWifi struct {
	networks []Network
	scanning bool
	got      chan [2]string
	result   chan error
}

func (f *fakeWifi) Scan() ([]Network, bool, error) { return f.networks, f.scanning, nil }
func (f *fakeWifi) Provision(ssid, password string) (string, error) {
	f.got <- [2]string{ssid, password}
	if err := <-f.result; err != nil {
		return "", err
	}
	return "http://192.0.2.10/", nil
}

type phone struct {
	t      *testing.T
	portal *portal
	open   bool
	local  string
}

func (p phone) do(method, target string, form url.Values, header ...string) (bool, *httptest.ResponseRecorder) {
	r := httptest.NewRequest(method, target, strings.NewReader(form.Encode()))
	if form != nil {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for i := 0; i < len(header); i += 2 {
		r.Header.Set(header[i], header[i+1])
	}
	r.RemoteAddr = "192.168.77.10:50000"
	r = r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey, &net.TCPAddr{IP: net.ParseIP(p.local), Port: 80}))
	w := httptest.NewRecorder()
	return p.portal.serve(w, r, p.open), w
}

func (p phone) page(target string, header ...string) string {
	p.t.Helper()
	ok, w := p.do("GET", target, nil, header...)
	if !ok || w.Code != 200 {
		p.t.Fatalf("%s: handled %v, status %d", target, ok, w.Code)
	}
	return w.Body.String()
}

const (
	appleProbe = "http://captive.apple.com/hotspot-detect.html"
	form       = "http://192.168.77.1" + wifiPath
)

func TestCaptiveRouting(t *testing.T) {
	p := phone{t: t, portal: newPortal(&fakeWifi{}), local: "192.168.77.1"}
	for _, u := range []string{"http://192.168.77.1/", "http://192.168.77.1/device/status", "http://jetkvm.local/"} {
		if ok, _ := p.do("GET", u, nil); ok {
			t.Fatalf("took over %s", u)
		}
	}
	lan := p
	lan.local = "192.0.2.68"
	for _, u := range []string{appleProbe, "http://192.0.2.68" + wifiPath} {
		if ok, _ := lan.do("GET", u, nil); ok {
			t.Fatalf("answered another interface: %s", u)
		}
	}
	if strings.Contains(p.page(appleProbe), "Success") {
		t.Fatal("the phone would not show the page")
	}
	if !strings.Contains(p.page("http://192.168.77.1"+keepPath), "http://192.168.77.1/") {
		t.Fatal("no address on the second page")
	}
	if !strings.Contains(p.page(appleProbe), "Success") {
		t.Fatal("phone would leave the network")
	}
	if _, w := p.do("GET", "http://connectivitycheck.gstatic.com/generate_204", nil); w.Code != 204 {
		t.Fatal("Android probe")
	}
}

func TestWifiFromSignInPage(t *testing.T) {
	wifi := &fakeWifi{networks: []Network{{SSID: `<b>"home"`, Secure: true}, {SSID: "cafe"}}, got: make(chan [2]string, 1), result: make(chan error)}
	p := phone{t: t, portal: newPortal(wifi), local: "192.168.77.1"}
	body := p.page(appleProbe, "Accept-Language", "ru-RU")
	if strings.Contains(body, "<b>\"home") || !strings.Contains(body, "home") || !strings.Contains(body, "без пароля") {
		t.Fatalf("network list: %s", body)
	}
	submit := func(ssid, other, password string) {
		t.Helper()
		_, w := p.do("POST", form, url.Values{"ssid": {ssid}, "other": {other}, "password": {password}, "token": {p.portal.token}}, "Origin", "http://captive.apple.com")
		if w.Code != http.StatusSeeOther {
			t.Fatalf("submit: %d", w.Code)
		}
	}
	waitFor := func(text string) string {
		t.Helper()
		for range 100 {
			if b := p.page(form); strings.Contains(b, text) {
				return b
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("no %q on the page", text)
		return ""
	}

	submit("cafe", "", "")
	if got := <-wifi.got; got != [2]string{"cafe", ""} {
		t.Fatal(got)
	}
	if !strings.Contains(p.page(form), "Connecting to") {
		t.Fatal("no progress")
	}
	submit("cafe", "", "") // a second tap must not start another attempt
	select {
	case <-wifi.got:
		t.Fatal("two attempts at once")
	case <-time.After(30 * time.Millisecond):
	}
	wifi.result <- errors.New("timed out")
	waitFor("Could not connect")

	submit("cafe", "hidden net", "test-password")
	if got := <-wifi.got; got != [2]string{"hidden net", "test-password"} {
		t.Fatal(got)
	}
	wifi.result <- ErrInput
	waitFor("at least 8 characters")

	submit("", "hidden net", "test-password")
	<-wifi.got
	wifi.result <- nil
	if b := waitFor("http://192.0.2.10/"); strings.Contains(b, "test-password") {
		t.Fatal("password on the page")
	}
	if !strings.Contains(p.page(appleProbe), "Success") {
		t.Fatal("phone would leave before the owner reads the address")
	}

	p.do("POST", form, url.Values{"ssid": {"evil"}, "token": {"guess"}})
	select {
	case <-wifi.got:
		t.Fatal("accepted a form of another site")
	case <-time.After(30 * time.Millisecond):
	}
	p.portal.reset()
	if !strings.Contains(p.page(appleProbe), "Connect the Q1 to Wi-Fi") {
		t.Fatal("old result shown on the next start")
	}
}

func TestOpenNetworkHasNoForm(t *testing.T) {
	wifi := &fakeWifi{networks: []Network{{SSID: "home", Secure: true}}, got: make(chan [2]string, 1)}
	p := phone{t: t, portal: newPortal(wifi), open: true, local: "192.168.77.1"}
	if b := p.page(appleProbe); strings.Contains(b, "<form") || strings.Contains(b, "home") || !strings.Contains(b, keepPath) {
		t.Fatalf("form on an open network: %s", b)
	}
	p.do("POST", form, url.Values{"ssid": {"home"}, "password": {"test-password"}, "token": {p.portal.token}})
	select {
	case <-wifi.got:
		t.Fatal("took a password over an open network")
	case <-time.After(30 * time.Millisecond):
	}
}

type browserWifi struct{}

func (browserWifi) Scan() ([]Network, bool, error) {
	return []Network{{SSID: "home", Secure: true}, {SSID: "cafe"}}, false, nil
}

func (browserWifi) Provision(ssid, password string) (string, error) {
	time.Sleep(time.Second)
	if ssid != "home" || password != "right-password" {
		return "", errors.New("wrong password")
	}
	return "http://192.0.2.10/", nil
}

// ui/tests/q1-sign-in-page.mjs starts this and opens the page in a browser.
func TestServeSignInPageToBrowser(t *testing.T) {
	addr := os.Getenv("Q1AP_BROWSER_ADDR")
	if addr == "" {
		t.Skip("needs the browser test")
	}
	portal := newPortal(browserWifi{})
	server := &http.Server{
		Addr:              addr,
		ReadHeaderTimeout: time.Second,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// The browser reaches the loopback; make it look like the access point.
			r = r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey, &net.TCPAddr{IP: Address.AsSlice(), Port: 80}))
			if !portal.serve(w, r, false) {
				http.NotFound(w, r)
			}
		}),
	}
	time.AfterFunc(40*time.Second, func() { _ = server.Close() })
	_ = server.ListenAndServe()
}
