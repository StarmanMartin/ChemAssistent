package replay

import (
	"encoding/json"
	"os"
	"testing"
)

type fixture struct {
	Clips []struct {
		Name  string
		Text  string
		Limit int
		Clip  *string
	}
	Chunks []struct {
		Name  string
		Items []Item
		Count int
	}
}

func TestEqualsPython(t *testing.T) {
	data, err := os.ReadFile("../../../testdata/compat/markdown/replay.json")
	if err != nil {
		t.Fatal(err)
	}
	var f fixture
	if err := json.Unmarshal(data, &f); err != nil {
		t.Fatal(err)
	}
	if len(f.Clips) == 0 || len(f.Chunks) == 0 {
		t.Fatal("empty fixture")
	}
	for _, c := range f.Clips {
		got, ok := Clip(c.Text, c.Limit)
		if ok != (c.Clip != nil) || (ok && got != *c.Clip) {
			t.Errorf("clip %s/%d: got %q %v, want %v", c.Name, c.Limit, got, ok, c.Clip)
		}
	}
	for _, c := range f.Chunks {
		if got := Chunk(c.Items); got != c.Count {
			t.Errorf("chunk %s: got %d, want %d", c.Name, got, c.Count)
		}
	}
}
