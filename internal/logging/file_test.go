package logging

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBoundedFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.log")
	b := &boundedFile{path: path, max: 100}
	for i := range 50 {
		if err := b.write([]byte(strings.Repeat(string(rune('a'+i%26)), 29) + "\n")); err != nil {
			t.Fatal(err)
		}
	}
	current, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	old, err := os.ReadFile(path + ".1")
	if err != nil {
		t.Fatal(err)
	}
	if len(current) > 100 || len(old) > 100 || !strings.HasSuffix(string(current), strings.Repeat("x", 29)+"\n") {
		t.Fatalf("kept %d and %d bytes: %q", len(current), len(old), current)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
		t.Fatal("log readable by others")
	}
}
