package q1ap

import (
	"html/template"
	"net/http"
	"strings"
)

type pageView struct {
	T                              map[string]string
	Lang                           string
	NoForm, Kept                   bool
	Joining, Done, Failed, Invalid bool
	Networks                       []Network
	Token                          string
	SSID, Address                  string
	URL, KeepPath, WifiPath        string
	Refresh                        int
}

var texts = map[string]map[string]string{
	"en": {
		"intro": "You are connected to the Q1. This network has no internet access.", "choose": "Connect the Q1 to Wi-Fi",
		"other": "Other network", "name": "Network name", "password": "Password", "connect": "Connect", "saved": "saved", "nopassword": "no password",
		"searching": "Searching for networks…", "none": "No networks found.", "again": "Search again",
		"joining": "Connecting to", "wait": "This takes up to a minute. Keep this page open.",
		"failed": "Could not connect. Check the password and the network. The Q1 uses only 2.4 GHz.", "invalid": "Check the network name and password. A password has at least 8 characters.",
		"done": "The Q1 is connected to", "next": "Connect this device to the same network and open", "ends": "The Q1's own network switches off in about a minute.",
		"panel": "Open the full KVM page instead", "open": "To choose a Wi-Fi network, stay connected and open the KVM page in your browser.", "kept": "Close this window, open your browser and go to", "stay": "Stay connected", "change": "Choose another network",
	},
	"ru": {
		"intro": "Вы подключены к Q1. Интернета в этой сети нет.", "choose": "Подключить Q1 к Wi-Fi",
		"other": "Другая сеть", "name": "Имя сети", "password": "Пароль", "connect": "Подключить", "saved": "сохранена", "nopassword": "без пароля",
		"searching": "Поиск сетей…", "none": "Сети не найдены.", "again": "Искать снова",
		"joining": "Подключение к", "wait": "Это займёт до минуты. Не закрывайте страницу.",
		"failed": "Не удалось подключиться. Проверьте пароль и сеть. Q1 работает только на 2,4 ГГц.", "invalid": "Проверьте имя сети и пароль. В пароле не меньше 8 символов.",
		"done": "Q1 подключён к сети", "next": "Подключите это устройство к той же сети и откройте", "ends": "Собственная сеть Q1 выключится примерно через минуту.",
		"panel": "Открыть полную панель KVM", "open": "Чтобы выбрать Wi-Fi, останьтесь в этой сети и откройте панель KVM в браузере.", "kept": "Закройте это окно, откройте браузер и перейдите на", "stay": "Остаться в сети", "change": "Выбрать другую сеть",
	},
}

// The page works without scripts, because sign-in windows restrict them.
var pageTemplate = template.Must(template.New("page").Parse(`<!DOCTYPE html>
<html lang="{{.Lang}}"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
{{- if .Refresh}}<meta http-equiv="refresh" content="{{.Refresh}};url={{.URL}}{{slice .WifiPath 1}}">{{end}}<title>JetKVM Q1</title>
<style>
*{box-sizing:border-box}body{font:17px/1.45 system-ui,sans-serif;max-width:27em;margin:1.5em auto;padding:0 1em;color:#0f172a;background:#fff}
h1{font-size:1.4em}h2{font-size:1.1em}label.n{display:flex;gap:.6em;align-items:center;padding:.65em .2em;border-bottom:1px solid #e2e8f0;overflow-wrap:anywhere}
small{color:#64748b;margin-left:auto;white-space:nowrap}input[type=text],input[type=password]{width:100%;font:inherit;padding:.6em;border:1px solid #94a3b8;border-radius:.4em;margin:.2em 0 .8em}
button,a.b{display:block;width:100%;font:inherit;padding:.75em;border:0;border-radius:.4em;background:#1d4ed8;color:#fff;text-align:center;text-decoration:none;margin-top:.6em}
.e{color:#b91c1c}a{color:#1d4ed8}details{padding:.65em .2em}
@media(prefers-color-scheme:dark){body{background:#0f172a;color:#f1f5f9}label.n{border-color:#334155}input[type=text],input[type=password]{background:#1e293b;color:inherit}a:not(.b){color:#93c5fd}.e{color:#fca5a5}small{color:#94a3b8}}
</style></head><body><h1>JetKVM Q1</h1>
{{if .Kept}}<p>{{.T.kept}} <b>{{.URL}}</b></p>
{{else if .Joining}}<p>{{.T.joining}} <b>{{.SSID}}</b>…</p><p>{{.T.wait}}</p>
{{else if .Done}}<h2>{{.T.done}} <b>{{.SSID}}</b></h2><p>{{.T.next}} <b>{{.Address}}</b></p><p>{{.T.ends}}</p><p><a href="{{.URL}}{{slice .WifiPath 1}}?again">{{.T.change}}</a></p>
{{else if .NoForm}}<p>{{.T.intro}}</p><p>{{.T.open}}</p><a class="b" href="{{.URL}}{{slice .KeepPath 1}}">{{.T.stay}}</a>
{{else}}<p>{{.T.intro}}</p><h2>{{.T.choose}}</h2>
{{if .Failed}}<p class="e" role="alert"><b>{{.SSID}}</b>: {{if .Invalid}}{{.T.invalid}}{{else}}{{.T.failed}}{{end}}</p>{{end}}
<form method="post" action="{{.URL}}{{slice .WifiPath 1}}" autocomplete="off"><input type="hidden" name="token" value="{{.Token}}">
{{range .Networks}}<label class="n"><input type="radio" name="ssid" value="{{.SSID}}"{{if eq .SSID $.SSID}} checked{{end}}><span>{{.SSID}}</span><small>{{if .Saved}}{{$.T.saved}}{{else if not .Secure}}{{$.T.nopassword}}{{end}}</small></label>
{{else}}<p>{{if .Refresh}}{{.T.searching}}{{else}}{{.T.none}}{{end}}</p>{{end}}
<details{{if not .Networks}} open{{end}}><summary>{{.T.other}}</summary><input type="text" name="other" maxlength="32" autocapitalize="none" autocorrect="off" spellcheck="false" aria-label="{{.T.name}}" placeholder="{{.T.name}}"></details>
<label>{{.T.password}}<input type="password" name="password" maxlength="64" autocomplete="off"></label>
<button type="submit">{{.T.connect}}</button></form>
<p><a href="{{.URL}}{{slice .WifiPath 1}}?again">{{.T.again}}</a></p><p><a href="{{.URL}}{{slice .KeepPath 1}}">{{.T.panel}}</a></p>{{end}}
</body></html>`))

func (v *pageView) render(w http.ResponseWriter, r *http.Request) {
	v.Lang = "en"
	if strings.HasPrefix(strings.ToLower(r.Header.Get("Accept-Language")), "ru") {
		v.Lang = "ru"
	}
	v.T = texts[v.Lang]
	if err := pageTemplate.Execute(w, v); err != nil {
		logger.Debug().Err(err).Msg("sign-in page not sent")
	}
}
