package kvm

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestQ1AccessPointPassword(t *testing.T) {
	useQ1Pro(t)
	oldPath := configPath
	configPath = t.TempDir() + "/config.json"
	oldHandlers := map[string]RPCHandler{}
	for _, name := range []string{"getQ1AccessPoint", "setQ1AccessPoint"} {
		oldHandlers[name] = rpcHandlers[name]
	}
	t.Cleanup(func() {
		configPath = oldPath
		q1AccessPoint.Store(nil)
		for name, h := range oldHandlers {
			if h.Func == nil {
				delete(rpcHandlers, name)
			}
		}
	})
	registerQ1AccessPoint()
	get := rpcHandlers["getQ1AccessPoint"].Func.(func() (Q1AccessPointStatus, error))
	set := rpcHandlers["setQ1AccessPoint"].Func.(func(bool, string) (Q1AccessPointStatus, error))

	if s, _ := get(); !s.Enabled || s.PasswordSet || s.Active || !strings.HasPrefix(s.SSID, "JetKVM-Q1") {
		t.Fatalf("initial state: %+v", s)
	}
	for _, bad := range []string{"short", strings.Repeat("a", 64), "пароль-сети"} {
		if s, err := set(true, bad); err == nil || s.PasswordSet {
			t.Fatalf("accepted %q", bad)
		}
	}
	const password = "only-for-this-test"
	if s, err := set(true, password); err != nil || !s.PasswordSet {
		t.Fatalf("save: %+v %v", s, err)
	}
	if s, err := set(false, ""); err != nil || s.Enabled || !s.PasswordSet {
		t.Fatalf("switching off lost the password: %+v %v", s, err)
	}
	if b, err := json.Marshal(config.Q1AccessPoint); err != nil || strings.Contains(string(b), password) {
		t.Fatal("password stored in clear text")
	}
	if q1AccessPointKey(config.Q1AccessPoint, "JetKVM-Q1-FFFF") != "" {
		t.Fatal("key of another network name used")
	}
}
