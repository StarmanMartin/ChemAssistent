package applog

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRotates(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state", "app.log")
	f, err := Open(path, 100, 1)
	if err != nil {
		t.Fatal(err)
	}
	line := strings.Repeat("x", 39) + "\n" // 40 bytes
	for i := 0; i < 5; i++ {
		if _, err := f.Write([]byte(line)); err != nil {
			t.Fatal(err)
		}
	}
	f.Close()
	cur, _ := os.ReadFile(path)
	old, err := os.ReadFile(path + ".1")
	if err != nil || len(cur) != 40 || len(old) != 80 { // 2 + 2, then the fifth line starts a new file...
		t.Fatalf("current %d, backup %d (%v)", len(cur), len(old), err)
	}
	if _, err := os.Stat(path + ".2"); err == nil {
		t.Fatal("one backup only")
	}
	// Reopening appends (a restart keeps the file).
	g, _ := Open(path, 100, 1)
	g.Write([]byte("more\n"))
	g.Close()
	cur, _ = os.ReadFile(path)
	if !strings.HasSuffix(string(cur), "more\n") || len(cur) != 45 {
		t.Fatalf("%d", len(cur))
	}
	if _, err := g.Write([]byte("x")); err == nil {
		t.Fatal("write after close")
	}
}
