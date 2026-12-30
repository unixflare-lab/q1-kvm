package q1wifi

import (
	"context"
	"net"
	"path/filepath"
	"testing"
	"time"
)

func TestNotableEvents(t *testing.T) {
	for in, want := range map[string]string{
		"<3>CTRL-EVENT-DISCONNECTED bssid=02:00:00:00:00:01 reason=4 locally_generated=1":                         "CTRL-EVENT-DISCONNECTED bssid=02:00:00:00:00:01 reason=4 locally_generated=1",
		`<3>CTRL-EVENT-SSID-TEMP-DISABLED id=0 ssid="my \"home\"" auth_failures=1 duration=10 reason=CONN_FAILED`: "CTRL-EVENT-SSID-TEMP-DISABLED id=0 ssid=… auth_failures=1 duration=10 reason=CONN_FAILED",
		"<3>CTRL-EVENT-SCAN-STARTED ": "",
		"PONG\n":                      "",
	} {
		if got := notable(in); got != want {
			t.Errorf("%q: got %q", in, got)
		}
	}
}

func TestWatchReadsEvents(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "wlan0")
	server, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: socket, Net: "unixgram"})
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	go func() {
		buf := make([]byte, 100)
		n, peer, err := server.ReadFromUnix(buf)
		if err != nil || string(buf[:n]) != "ATTACH" {
			return
		}
		for _, m := range []string{"OK\n", "<3>CTRL-EVENT-SCAN-STARTED ", "<3>CTRL-EVENT-DISCONNECTED bssid=x reason=3"} {
			_, _ = server.WriteToUnix([]byte(m), peer)
		}
	}()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	got := make(chan string, 1)
	go New(socket, "").Watch(ctx, func(e string) { got <- e })
	select {
	case e := <-got:
		if e != "CTRL-EVENT-DISCONNECTED bssid=x reason=3" {
			t.Fatal(e)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no event")
	}
}
