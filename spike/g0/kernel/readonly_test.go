package main

import (
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"testing"
)

type roCase struct {
	Code   string `json:"code"`
	OK     bool   `json:"ok"`
	Reason string `json:"reason"`
}

func loadROTable(t *testing.T) []roCase {
	t.Helper()
	b, err := os.ReadFile("testdata/readonly.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []roCase
	if err := json.Unmarshal(b, &cases); err != nil {
		t.Fatal(err)
	}
	return cases
}

func TestReadOnlyTableWellFormed(t *testing.T) {
	cases := loadROTable(t)
	var ok, bad int
	for _, c := range cases {
		if c.OK && c.Reason != "" || !c.OK && c.Reason == "" || c.Code == "" {
			t.Errorf("malformed case %+v", c)
		}
		if c.OK {
			ok++
		} else {
			bad++
		}
	}
	if ok < 3 || bad < 8 {
		t.Fatalf("table too thin: %d allowed, %d refused", ok, bad)
	}
}

// py/readonly.py is a verbatim copy of agent.py's guard: keep them in sync.
func TestReadOnlyPyInSyncWithAgent(t *testing.T) {
	agent, err := os.ReadFile("../../../agent.py")
	if err != nil {
		t.Skip("agent.py not next to the spike: " + err.Error())
	}
	a := string(agent)
	start, end := strings.Index(a, "MUTATING_CALLS = {"), strings.Index(a, "def view_page(")
	if start < 0 || end < start {
		t.Fatal("markers not found in agent.py")
	}
	norm := func(s string) string {
		return strings.TrimSpace(regexp.MustCompile(`\n{3,}`).ReplaceAllString(s, "\n\n"))
	}
	want := norm(a[start:end])
	got := norm(pySource("readonly.py"))
	if !strings.Contains(got, want) {
		t.Fatal("py/readonly.py differs from agent.py's looks_read_only block; re-copy it")
	}
}
