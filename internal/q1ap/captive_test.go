package q1ap

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
)

func TestCaptivePage(t *testing.T) {
	kept := map[netip.Addr]bool{}
	get := func(local, url string) (bool, *httptest.ResponseRecorder) {
		r := httptest.NewRequest("GET", url, nil)
		r.RemoteAddr = "192.168.77.10:50000"
		r = r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey, &net.TCPAddr{IP: net.ParseIP(local), Port: 80}))
		w := httptest.NewRecorder()
		ok := serveCaptive(w, r, func(a netip.Addr) bool { return kept[a] }, func(a netip.Addr) { kept[a] = true })
		return ok, w
	}
	for _, c := range [][2]string{
		{"192.0.2.68", "http://captive.apple.com/hotspot-detect.html"}, // another interface
		{"192.168.77.1", "http://192.168.77.1/"},
		{"192.168.77.1", "http://192.168.77.1/device/status"},
		{"192.168.77.1", "http://jetkvm.local/"},
	} {
		if ok, _ := get(c[0], c[1]); ok {
			t.Fatalf("took over %s", c[1])
		}
	}
	ok, w := get("192.168.77.1", "http://captive.apple.com/hotspot-detect.html")
	if !ok || strings.Contains(w.Body.String(), "Success") || !strings.Contains(w.Body.String(), keepPath) {
		t.Fatalf("no sign-in page: %s", w.Body)
	}
	if ok, w = get("192.168.77.1", "http://192.168.77.1"+keepPath); !ok || !strings.Contains(w.Body.String(), "http://192.168.77.1/") {
		t.Fatal("no address on the second page")
	}
	if ok, w = get("192.168.77.1", "http://captive.apple.com/hotspot-detect.html"); !ok || !strings.Contains(w.Body.String(), "Success") {
		t.Fatal("phone would leave the network")
	}
	if _, w = get("192.168.77.1", "http://connectivitycheck.gstatic.com/generate_204"); w.Code != 204 {
		t.Fatal("Android probe")
	}
}
