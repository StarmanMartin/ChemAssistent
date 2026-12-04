package agent

import (
	"context"
	"testing"
)

func TestCallFrom(t *testing.T) {
	if id, sub := CallFrom(context.Background()); id != "" || sub != nil {
		t.Fatal("empty context")
	}
	s := &Subagent{ID: "call_1", Index: 1, Task: "t"}
	id, sub := CallFrom(WithCall(context.Background(), "call_9", s))
	if id != "call_9" || sub != s {
		t.Fatalf("%q %v", id, sub)
	}
}
