package q1ap

import (
	"fmt"
	"html"
	"net"
	"net/http"
	"net/netip"
	"strings"
)

const keepPath = "/q1-keep-connection"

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

// foreignHost reports whether the request was meant for some other server and
// came here only because the access point resolves every name to the Q1.
func foreignHost(r *http.Request) bool {
	local, ok := r.Context().Value(http.LocalAddrContextKey).(*net.TCPAddr)
	if !ok || local.AddrPort().Addr().Unmap() != Address {
		return false
	}
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return host != Address.String() && !strings.HasSuffix(strings.ToLower(strings.TrimSuffix(host, ".")), ".local")
}

func page(russian bool, kept bool) string {
	title, text, link := "JetKVM", "", ""
	url := "http://" + Address.String() + "/"
	if kept {
		text = fmt.Sprintf("Close this window, open your browser and go to <b>%s</b>", url)
		if russian {
			text = fmt.Sprintf("Закройте это окно, откройте браузер и перейдите на <b>%s</b>", url)
		}
	} else {
		text = "You are connected to the Q1. This network has no internet access. Tap the button so that your device stays connected."
		link = "Stay connected"
		if russian {
			text = "Вы подключены к Q1. В этой сети нет интернета. Нажмите кнопку, чтобы устройство не отключилось."
			link = "Остаться в сети"
		}
		link = fmt.Sprintf(`<p><a href="http://%s%s">%s</a></p>`, Address, keepPath, html.EscapeString(link))
	}
	return `<!DOCTYPE html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>` + title +
		`</title><style>body{font:18px/1.5 system-ui,sans-serif;max-width:26em;margin:3em auto;padding:0 1em;color:#0f172a}a{display:block;padding:.8em;border-radius:.4em;background:#1d4ed8;color:#fff;text-align:center;text-decoration:none}</style></head><body><h1>JetKVM Q1</h1><p>` +
		text + `</p>` + link + `</body></html>`
}

// serveCaptive handles requests that belong to the sign-in page of a phone. It
// reports false for everything else, which the normal server answers.
func serveCaptive(w http.ResponseWriter, r *http.Request, kept func(netip.Addr) bool, keep func(netip.Addr)) bool {
	own := r.Host == Address.String() && r.URL.Path == keepPath
	if !own && !foreignHost(r) {
		return false
	}
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	client := peer.Addr().Unmap()
	w.Header().Set("Cache-Control", "no-store")
	if own {
		keep(client)
	} else if answer, ok := probeAnswers[r.URL.Path]; ok && kept(client) {
		w.WriteHeader(answer.status)
		_, _ = w.Write([]byte(answer.body))
		return true
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	russian := strings.HasPrefix(strings.ToLower(r.Header.Get("Accept-Language")), "ru")
	_, _ = w.Write([]byte(page(russian, own)))
	return true
}
