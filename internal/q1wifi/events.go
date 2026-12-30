package q1wifi

import (
	"context"
	"errors"
	"os"
	"regexp"
	"strings"
	"time"
)

var (
	notableEvents = []string{
		"CTRL-EVENT-CONNECTED", "CTRL-EVENT-DISCONNECTED", "CTRL-EVENT-ASSOC-REJECT", "CTRL-EVENT-AUTH-REJECT",
		"CTRL-EVENT-SSID-TEMP-DISABLED", "CTRL-EVENT-BEACON-LOSS", "CTRL-EVENT-SAE-UNKNOWN-PASSWORD-IDENTIFIER", "CTRL-EVENT-TERMINATING",
	}
	eventSSID = regexp.MustCompile(`ssid="(?:[^"\\]|\\.)*"`)
)

// notable returns the event to log, without the network name, or "".
func notable(event string) string {
	if i := strings.IndexByte(event, '>'); strings.HasPrefix(event, "<") && i > 0 {
		event = event[i+1:]
	}
	for _, name := range notableEvents {
		if strings.HasPrefix(event, name) {
			return strings.TrimSpace(eventSSID.ReplaceAllString(event, "ssid=…"))
		}
	}
	return ""
}

// Watch reports why the Wi-Fi connection starts and ends, until ctx is done.
func (s *Station) Watch(ctx context.Context, report func(event string)) {
	for ctx.Err() == nil {
		s.watch(ctx, report)
		select {
		case <-ctx.Done():
		case <-time.After(3 * time.Second):
		}
	}
}

func (s *Station) watch(ctx context.Context, report func(string)) {
	conn, err := openControl(s.socket)
	if err != nil {
		return
	}
	defer conn.Close()
	if reply, err := exchange(conn, "ATTACH"); err != nil || reply != "OK" {
		return
	}
	defer func() { _, _ = exchange(conn, "DETACH") }()
	buf := make([]byte, 4096)
	for silent := false; ctx.Err() == nil; {
		_ = conn.SetDeadline(time.Now().Add(20 * time.Second))
		n, err := conn.Read(buf)
		if errors.Is(err, os.ErrDeadlineExceeded) {
			// A restarted wpa_supplicant no longer knows this listener.
			if silent {
				return
			}
			silent = true
			if _, err := conn.Write([]byte("PING")); err != nil {
				return
			}
			continue
		}
		if err != nil {
			return
		}
		silent = false
		if event := notable(string(buf[:n])); event != "" {
			report(event)
		}
	}
}
