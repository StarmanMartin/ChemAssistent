package config

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/paths"
)

// SaveLockWait is how long a save waits for another program's save (they take
// milliseconds unless the keyring asks to be unlocked); then an error.
var SaveLockWait = 10 * time.Second

// Stamp identifies a state of config.json (path, inode, mtime, size): a save
// in another process changes it. Valid is false while the file is absent.
type Stamp struct {
	Valid   bool
	Path    string
	Inode   uint64
	MtimeNs int64
	Size    int64
}

// FileStamp is the stamp of config.json now.
func FileStamp() Stamp {
	path := paths.ConfigFile()
	info, err := os.Stat(path)
	if err != nil {
		return Stamp{}
	}
	return Stamp{Valid: true, Path: path, Inode: inodeOf(info), MtimeNs: info.ModTime().UnixNano(), Size: info.Size()}
}

// WritePrivateJSON atomically writes JSON (indent 2, trailing newline, like
// write_private_json) readable only by the user.
func WritePrivateJSON(path string, v any) error {
	data, err := Encode(v, true)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	// Created with mode 0600 from the start: it holds secrets.
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, werr := f.Write(append(data, '\n'))
	cerr := f.Close()
	if werr == nil {
		werr = cerr
	}
	if werr != nil {
		os.Remove(tmp)
		return werr
	}
	_ = os.Chmod(tmp, 0o600)
	if err := paths.Replace(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

// EnsureExampleConfig creates config.json from Example() when there is none.
func EnsureExampleConfig() error {
	if err := os.MkdirAll(paths.ConfigDir(), 0o755); err != nil {
		return err
	}
	if _, err := os.Stat(paths.ConfigFile()); err == nil {
		return nil
	}
	return WritePrivateJSON(paths.ConfigFile(), Example())
}

// readFile is config.json as a Map (an unreadable or invalid file is empty).
func readFile() *Map {
	m, _ := readFileChecked()
	return m
}

// readFileChecked is readFile that also returns why config.json could not be
// read (config.py's _read_file raises OSError): a caller that writes the file
// back must not replace it with an empty Map then. Invalid JSON is an empty
// Map without an error, as in Python.
func readFileChecked() (*Map, error) {
	_ = EnsureExampleConfig()
	data, err := os.ReadFile(paths.ConfigFile())
	if err != nil {
		return NewMap(), err
	}
	m, err := ParseMap(data)
	if err != nil {
		return NewMap(), nil
	}
	return m, nil
}

// saveLock is held by every SaveRawConfig, across processes (the app's
// migration, the settings, the installer), so that one save writes the keyring
// and the file before another starts. The system drops it when a process dies;
// the lock file (config.json.lock) stays. The returned function releases it.
func saveLock() (release func(), err error) {
	path := paths.ConfigFile() + ".lock"
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(SaveLockWait)
	for {
		if err := lockFile(f); err == nil {
			break
		}
		if !time.Now().Before(deadline) {
			f.Close()
			return nil, fmt.Errorf("another program is saving the settings (%s is locked)", path)
		}
		time.Sleep(50 * time.Millisecond)
	}
	return func() {
		_ = unlockFile(f)
		f.Close()
	}, nil
}
