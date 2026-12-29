package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func ledFixture(t *testing.T) (string, func() string) {
	t.Helper()
	root := t.TempDir()
	pins := []string{"gpio66", "gpio67", "gpio68"}
	for _, pin := range pins {
		dir := filepath.Join(root, "class/gpio", pin)
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "value"), []byte("1"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	return root, func() string {
		var levels string
		for _, pin := range pins {
			b, err := os.ReadFile(filepath.Join(root, "class/gpio", pin, "value"))
			if err != nil {
				t.Fatal(err)
			}
			levels += string(b)
		}
		return levels
	}
}

// seen samples the red, green and blue levels until every wanted state has appeared.
func seen(t *testing.T, levels func() string, want ...string) {
	t.Helper()
	missing := map[string]bool{}
	for _, state := range want {
		missing[state] = true
	}
	for deadline := time.Now().Add(5 * time.Second); len(missing) > 0; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("LED states never shown: %v", missing)
		}
		delete(missing, levels())
	}
}

func TestHandoffLED(t *testing.T) {
	root, levels := ledFixture(t)
	mode := filepath.Join(t.TempDir(), "mode")
	led := startHandoffLED(root, mode, 20*time.Millisecond)
	if led == nil {
		t.Fatal("LED did not start")
	}
	seen(t, levels, "101", "110")
	led.fail()
	seen(t, levels, "011", "111")
	led.finish()
	led.finish()

	if err := os.WriteFile(mode, []byte("off\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if startHandoffLED(root, mode, time.Second) != nil {
		t.Fatal("LED started although the user switched it off")
	}
	missing := startHandoffLED(t.TempDir(), filepath.Join(root, "none"), time.Second)
	if missing != nil {
		t.Fatal("LED started without its GPIOs")
	}
	missing.fail()
	missing.finish()
}
