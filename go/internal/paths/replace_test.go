package paths

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestReplace(t *testing.T) {
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "a.tmp"), filepath.Join(dir, "a")
	for _, content := range []string{"one", "two"} {
		if err := os.WriteFile(src, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := Replace(src, dst); err != nil {
			t.Fatal(err)
		}
		if got, _ := os.ReadFile(dst); string(got) != content {
			t.Fatalf("%q", got)
		}
	}
	if err := Replace(filepath.Join(dir, "missing"), dst); err == nil {
		t.Fatal("no error for a missing source")
	}
}

func TestTransientRename(t *testing.T) {
	wrap := &os.LinkError{Op: "rename", Err: syscall.Errno(5)}
	if !transientRename(wrap) || !transientRename(&os.LinkError{Err: syscall.Errno(32)}) {
		t.Fatal("access denied / sharing violation not transient")
	}
	if transientRename(&os.LinkError{Err: syscall.Errno(2)}) || transientRename(os.ErrNotExist) {
		t.Fatal("not found is not transient")
	}
}
