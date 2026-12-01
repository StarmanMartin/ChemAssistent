package jobs

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
	"github.com/StarmanMartin/ChemAssistent/go/internal/paths"
)

func fixture(name string) string {
	return filepath.Join("..", "..", "testdata", "compat", "jobs", name)
}

func copyRegistry(t *testing.T) {
	t.Helper()
	raw, err := os.ReadFile(fixture("jobs.json"))
	if err != nil {
		t.Fatal(err)
	}
	_ = os.MkdirAll(filepath.Dir(paths.JobsFile()), 0o700)
	if err := os.WriteFile(paths.JobsFile(), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestCompatReadPythonRegistry: the jobs.json Python's Jobs class wrote is read to the same values.
func TestCompatReadPythonRegistry(t *testing.T) {
	stateDir(t)
	copyRegistry(t)
	jobs := New(noop, nil)
	list := jobs.List("")
	if len(list) != 6 {
		t.Fatalf("%d jobs", len(list))
	}
	by := map[string]Job{}
	for _, j := range list {
		by[j.ID] = j
	}
	one := by["job-000001"]
	if one.State != "running" || one.Problem != "slow server" || one.Purpose != "A long calculation ü" || one.Started != 1000.5 ||
		one.Finished != nil || !one.Wake || one.Kernel != "k1" || one.Server != "http://jupyter.test" {
		t.Errorf("%+v", one)
	}
	if two := by["job-000002"]; !two.Delivered || two.Finished == nil || *two.Finished != 4102444800.0 || two.Report != "It ran.\nSecond line – ü" {
		t.Errorf("%+v", two)
	}
	if three := by["job-000003"]; three.State != "cancelling" || three.Wake || three.Purpose != "" || three.Conversation != "conv-2" {
		t.Errorf("%+v", three)
	}
	if four := by["job-000004"]; !four.Notified || four.Problem != "connection refused" || four.Stopped {
		t.Errorf("%+v", four)
	}
	if five := by["job-000005"]; !five.Stopped || five.Wake || five.State != "cancelled" {
		t.Errorf("%+v", five)
	}
	if string(by["job-000006"].Extra["future"]) == "" {
		t.Error("unknown key")
	}
	if !reflect.DeepEqual(ids(jobs.Undelivered("conv-1")), []string{"job-000004", "job-000005", "job-000006"}) {
		t.Errorf("%v", ids(jobs.Undelivered("conv-1")))
	}
	if !reflect.DeepEqual(ids(jobs.Undelivered("conv-2")), []string{}) { // job-000003 is cancelling
		t.Error("conv-2")
	}
	// A Go update keeps the key Go does not know.
	jobs.Update("job-000006", "", func(j *Job) { j.Problem = "p" })
	raw, _ := os.ReadFile(paths.JobsFile())
	var back []map[string]any
	_ = json.Unmarshal(raw, &back)
	if !reflect.DeepEqual(back[5]["future"], map[string]any{"nested": []any{1.0, 2.5, nil, true, "ü"}}) {
		t.Errorf("%v", back[5])
	}
}

type reportCase struct {
	Job      Job      `json:"job"`
	Status   Status   `json:"status"`
	Finish   Finish   `json:"finish"`
	Expected string   `json:"expected"`
	_        struct{} `json:"-"`
}

// TestCompatReports: Report() makes the very texts Python's report() made.
func TestCompatReports(t *testing.T) {
	raw, err := os.ReadFile(fixture("reports.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cases map[string]reportCase
	if err := json.Unmarshal(raw, &cases); err != nil || len(cases) < 10 {
		t.Fatal(err, len(cases))
	}
	for name, c := range cases {
		if got := Report(c.Job, c.Status, c.Finish); got != c.Expected {
			t.Errorf("%s:\n got %q\nwant %q", name, got, c.Expected)
		}
	}
}

func finishedOnly(t *testing.T, from *Jobs) *Jobs {
	t.Helper()
	stateDir(t) // a scratch registry
	jobs := New(noop, nil)
	for _, j := range from.List("") {
		if j.IsFinished() {
			jobs.Add(j)
		}
	}
	jobs.LoadConfig = func() (config.Config, error) { return config.Config{}, os.ErrNotExist }
	return jobs
}

// TestCompatInfo: Info() says what Python's info() said about the finished jobs.
func TestCompatInfo(t *testing.T) {
	stateDir(t)
	copyRegistry(t)
	source := New(noop, nil)
	jobs := finishedOnly(t, source)
	raw, _ := os.ReadFile(fixture("info.json"))
	var want map[string]string
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatal(err)
	}
	for conv, text := range want {
		if got := jobs.Info(conv); got != text {
			t.Errorf("%s:\n got %q\nwant %q", conv, got, text)
		}
	}
}

// TestCompatWrite writes what Python's `make_jobs.py --check <dir>` verifies. It runs only with
// CHEMASSISTENT_COMPAT_OUT=<dir> (and never starts Python): Go reads the fixture registry and goes on
// with Cancel, MarkDelivered and Add.
func TestCompatWrite(t *testing.T) {
	out := os.Getenv("CHEMASSISTENT_COMPAT_OUT")
	if out == "" {
		t.Skip("CHEMASSISTENT_COMPAT_OUT is not set")
	}
	state := filepath.Join(out, "state")
	t.Setenv("XDG_STATE_HOME", state)
	t.Setenv("LOCALAPPDATA", state)
	_ = os.Remove(paths.JobsFile())
	copyRegistry(t)
	jobs := New(noop, nil)
	if !jobs.Cancel("job-000001") {
		t.Fatal("cancel")
	}
	jobs.MarkDelivered([]Job{{ID: "job-000004"}})
	jobs.Add(Job{ID: "job-go-1", Conversation: "conv-1", Purpose: "Written by Go – ü", Server: "http://jupyter.test",
		Folder: "ChemAssistent/conv-1", Kernel: "k2", NotebookURL: "http://jupyter.test/lab/tree/jobs/job-go-1.ipynb",
		Started: 1700000000.25, State: "running", Wake: true})
	info := finishedOnly(t, jobs).Info("conv-1") // (finishedOnly redirects the state: write below)
	if err := os.WriteFile(filepath.Join(out, "info.txt"), []byte(info), 0o644); err != nil {
		t.Fatal(err)
	}
}
