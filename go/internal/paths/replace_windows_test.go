//go:build windows

package paths

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// The real case: a reader holds the target open (no FILE_SHARE_DELETE) while it is replaced.
func TestReplaceWaitsForAReader(t *testing.T) {
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "a.tmp"), filepath.Join(dir, "a")
	if err := os.WriteFile(dst, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(src, []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	reader, err := os.Open(dst)
	if err != nil {
		t.Fatal(err)
	}
	go func() { time.Sleep(150 * time.Millisecond); reader.Close() }()
	if err := Replace(src, dst); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(dst); string(got) != "new" {
		t.Fatalf("%q", got)
	}
}
