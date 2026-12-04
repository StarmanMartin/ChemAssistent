package uilogic

import (
	"reflect"
	"testing"
)

func TestInputHistoryWalk(t *testing.T) {
	h := NewInputHistory([]string{"c", " b ", "", "c", "a", "b"})
	if h.Len() != 3 {
		t.Fatalf("Len = %d, want 3 (deduplicated, trimmed, empty dropped)", h.Len())
	}
	if _, ok := h.Next(); ok {
		t.Fatal("Next without a walk must do nothing")
	}
	if s, ok := h.Prev("draft"); !ok || s != "c" {
		t.Fatalf("Prev 1 = %q %v", s, ok)
	}
	if s, _ := h.Prev("ignored"); s != "b" {
		t.Fatalf("Prev 2 = %q", s)
	}
	if s, _ := h.Prev(""); s != "a" {
		t.Fatalf("Prev 3 = %q", s)
	}
	if _, ok := h.Prev(""); ok {
		t.Fatal("Prev past the oldest must fail")
	}
	if s, _ := h.Next(); s != "b" {
		t.Fatalf("Next = %q", s)
	}
	h.Next()
	if s, ok := h.Next(); !ok || s != "draft" || h.Walking() {
		t.Fatalf("Next past the newest = %q %v walking=%v, want the draft and the end", s, ok, h.Walking())
	}
	if _, ok := h.Next(); ok {
		t.Fatal("the walk is over")
	}
}

func TestInputHistoryResetAndAdd(t *testing.T) {
	h := NewInputHistory([]string{"b", "a"})
	h.Prev("x")
	h.Reset()
	if h.Walking() {
		t.Fatal("Reset ends the walk")
	}
	if s, _ := h.Prev("new draft"); s != "b" {
		t.Fatalf("after Reset Prev = %q", s)
	}
	h.Add("a")
	h.Add("   ")
	var got []string
	for {
		s, ok := h.Prev("")
		if !ok {
			break
		}
		got = append(got, s)
	}
	if !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Fatalf("after Add: %v", got)
	}
	if _, ok := NewInputHistory(nil).Prev("d"); ok {
		t.Fatal("empty history")
	}
}
