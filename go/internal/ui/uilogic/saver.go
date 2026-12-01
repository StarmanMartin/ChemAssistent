// Package uilogic holds the GTK-free logic of the dock, Explorer and Details panels (testable with
// CGO_ENABLED=0): the layout saver, the Explorer's request worker and row texts, the Details panel's
// view-model reader and navigation state.
package uilogic

import (
	"log"
	"sync"
	"time"
)

// SettingSaver saves one UI setting (config.SaveSetting: the config lock may wait for another program) in
// a goroutine: one write at a time, in order, the newest value last; values handed in meanwhile collapse
// into the newest. Latest is that newest value at once (a new window starts from it, written or not);
// failures are logged, never shown (app.py SettingSaver).
type SettingSaver struct {
	Key  string
	save func(key string, value any) error

	mu      sync.Mutex
	latest  any
	has     bool
	pending bool
	running bool
	done    chan struct{}
}

// NewSettingSaver makes a saver for key; save writes one value (config.SaveSetting).
func NewSettingSaver(key string, save func(key string, value any) error) *SettingSaver {
	return &SettingSaver{Key: key, save: save}
}

// Save records value as the newest and writes it in the saver's goroutine.
func (s *SettingSaver) Save(value any) {
	s.mu.Lock()
	s.latest, s.has, s.pending = value, true, true
	if !s.running {
		s.running = true
		s.done = make(chan struct{})
		go s.run(s.done)
	}
	s.mu.Unlock()
}

// Latest is the newest value handed to Save (nil, false before the first).
func (s *SettingSaver) Latest() (any, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.latest, s.has
}

func (s *SettingSaver) run(done chan struct{}) {
	defer close(done)
	for {
		s.mu.Lock()
		if !s.pending {
			s.running = false
			s.mu.Unlock()
			return
		}
		s.pending = false
		value := s.latest
		s.mu.Unlock()
		func() {
			defer func() {
				if r := recover(); r != nil { // the goroutine must go on with the next value
					log.Printf("could not save %s: %v", s.Key, r)
				}
			}()
			if err := s.save(s.Key, value); err != nil {
				log.Printf("could not save %s: %v", s.Key, err)
			}
		}()
	}
}

// Flush waits (at most timeout) until the last value is written.
func (s *SettingSaver) Flush(timeout time.Duration) {
	s.mu.Lock()
	done := s.done
	running := s.running
	s.mu.Unlock()
	if !running || done == nil {
		return
	}
	select {
	case <-done:
	case <-time.After(timeout):
	}
}
