package eln

import (
	"context"
	"testing"
	"time"
)

// A slow login must not block the Source's other calls: SaveTypes runs on the GTK main thread
// (the Types popover) and froze the window while a request waited in the login (code review of #46).
func TestASlowLoginDoesNotBlockSaveTypes(t *testing.T) {
	f := newFake(t, "4.0.2")
	f.slowLogin = 2 * time.Second
	s := f.source(nil)
	started := make(chan struct{})
	go func() {
		close(started)
		_, _ = s.Collections(context.Background()) // waits in the slow login
	}()
	<-started
	time.Sleep(200 * time.Millisecond) // the request is in the login now
	begin := time.Now()
	if err := s.SaveTypes([]string{"sample"}, []string{"sample", "reaction"}); err != nil {
		t.Fatal(err)
	}
	if waited := time.Since(begin); waited > 500*time.Millisecond {
		t.Fatalf("SaveTypes waited %v for the login", waited)
	}
}
