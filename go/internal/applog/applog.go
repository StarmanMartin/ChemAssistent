// Package applog is the GUI app's log file on Windows (app.py main(): a RotatingFileHandler on
// STATE_DIR/app.log, 1 MB, one backup): the windowed exe has no console and Windows has no journal.
package applog

import (
	"os"
	"path/filepath"
	"strconv"
	"sync"
)

// Defaults of app.py.
const (
	MaxBytes = 1_000_000
	Backups  = 1
)

// File is an io.WriteCloser that moves path to path.1 (path.2, ...) when a write would take it over
// MaxBytes. Safe for concurrent use.
type File struct {
	mu      sync.Mutex
	path    string
	max     int64
	backups int
	file    *os.File
	size    int64
}

// Open opens (creating the folder) the log file for appending.
func Open(path string, maxBytes int64, backups int) (*File, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	f := &File{path: path, max: maxBytes, backups: backups}
	if err := f.open(); err != nil {
		return nil, err
	}
	return f, nil
}

func (f *File) open() error {
	file, err := os.OpenFile(f.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	st, err := file.Stat()
	if err != nil {
		file.Close()
		return err
	}
	f.file, f.size = file, st.Size()
	return nil
}

func (f *File) rotate() error {
	f.file.Close()
	f.file = nil
	if f.backups > 0 {
		for i := f.backups - 1; i >= 1; i-- {
			_ = os.Rename(f.path+"."+strconv.Itoa(i), f.path+"."+strconv.Itoa(i+1))
		}
		_ = os.Rename(f.path, f.path+".1")
	} else {
		_ = os.Remove(f.path)
	}
	return f.open()
}

// Write appends p.
func (f *File) Write(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.file == nil {
		return 0, os.ErrClosed
	}
	if f.max > 0 && f.size > 0 && f.size+int64(len(p)) > f.max {
		if err := f.rotate(); err != nil {
			return 0, err
		}
	}
	n, err := f.file.Write(p)
	f.size += int64(n)
	return n, err
}

// Close closes the file.
func (f *File) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.file == nil {
		return nil
	}
	err := f.file.Close()
	f.file = nil
	return err
}
