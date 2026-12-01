package jobs

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
	"github.com/StarmanMartin/ChemAssistent/go/internal/paths"
)

// stateDir redirects every folder of the app into a throwaway directory (the state_dir fixture).
func stateDir(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(root, "state"))
	t.Setenv("APPDATA", filepath.Join(root, "config"))
	t.Setenv("LOCALAPPDATA", filepath.Join(root, "state"))
	oldPoll, oldKeep := Poll, KeepS
	t.Cleanup(func() { Poll, KeepS = oldPoll, oldKeep })
	return paths.StateDir()
}

func noop() {}

func makeJobs(t *testing.T) *Jobs {
	t.Helper()
	stateDir(t)
	return New(noop, nil)
}

func now() float64 { return nowSeconds() }

func aJob(change ...func(*Job)) Job {
	job := Job{ID: NewID(), Conversation: "conv-1", Purpose: "A long calculation", Server: "http://jupyter.test",
		Folder: "ChemAssistent/conv-1", Kernel: "k1", NotebookURL: "http://jupyter.test/lab/tree/jobs/job-x.ipynb",
		Started: now() - 65, State: "running", Wake: true}
	for _, c := range change {
		c(&job)
	}
	return job
}

func finishedAt(f float64) func(*Job) { return func(j *Job) { j.Finished = &f } }
func state(s string) func(*Job)       { return func(j *Job) { j.State = s } }

func ids(list []Job) []string {
	out := []string{}
	for _, j := range list {
		out = append(out, j.ID)
	}
	return out
}

// --- the registry ---------------------------------------------------------------

func TestJobsSurviveARestart(t *testing.T) {
	jobs := makeJobs(t)
	job := aJob()
	jobs.Add(job)
	if jobs.List("")[0].ID != job.ID {
		t.Fatal("list")
	}
	raw, err := os.ReadFile(paths.JobsFile())
	if err != nil || len(raw) == 0 {
		t.Fatal("no file", err)
	}
	var check []map[string]any
	if json.Unmarshal(raw, &check) != nil || len(check) != 1 || !strings.HasSuffix(string(raw), "]\n") {
		t.Errorf("%s", raw)
	}
	if info, _ := os.Stat(paths.JobsFile()); info.Mode().Perm() != 0o600 && !paths.Windows {
		t.Errorf("mode %v", info.Mode())
	}

	// A second Jobs (as after a restart of the app) reads the same registry.
	again := New(noop, nil)
	if !reflect.DeepEqual(ids(again.List("")), []string{job.ID}) {
		t.Fatal("restart")
	}
	if !again.Update(job.ID, "", func(j *Job) { j.State, j.Finished = "done", ptr(123.0) }) {
		t.Fatal("update")
	}
	if New(noop, nil).List("")[0].State != "done" {
		t.Error("not persisted")
	}
}

func ptr[T any](v T) *T { return &v }

func TestUpdateAndListFiltering(t *testing.T) {
	jobs := makeJobs(t)
	one, other := aJob(func(j *Job) { j.Conversation = "conv-1" }), aJob(func(j *Job) { j.Conversation = "conv-2" })
	jobs.Add(one)
	jobs.Add(other)
	if !reflect.DeepEqual(ids(jobs.List("conv-2")), []string{other.ID}) {
		t.Error("filter")
	}
	if !jobs.Update(other.ID, "running", func(j *Job) { j.State = "done" }) {
		t.Error("only running")
	}
	if jobs.Update(other.ID, "running", func(j *Job) { j.State = "running" }) { // it is no longer running
		t.Error("changed a job that is not running")
	}
	if jobs.Update("job-nope", "", func(j *Job) {}) {
		t.Error("unknown job")
	}
}

func TestUndeliveredAndMarkDelivered(t *testing.T) {
	jobs := makeJobs(t)
	done, running := aJob(state("done"), finishedAt(now())), aJob()
	jobs.Add(done)
	jobs.Add(running)
	if !reflect.DeepEqual(ids(jobs.Undelivered("")), []string{done.ID}) {
		t.Fatal("undelivered")
	}
	jobs.MarkDelivered(jobs.Undelivered(""))
	if len(jobs.Undelivered("")) != 0 {
		t.Error("still undelivered")
	}
}

func TestOnChangeIsCalled(t *testing.T) {
	stateDir(t)
	var calls atomic.Int32
	jobs := New(func() { calls.Add(1) }, nil)
	jobs.Add(aJob(state("done"), finishedAt(now())))
	if calls.Load() != 0 { // Add is silent; only ends and deliveries notify
		t.Fatal("Add notified")
	}
	jobs.MarkDelivered(jobs.Undelivered(""))
	if calls.Load() == 0 {
		t.Error("no call")
	}
	jobs.MarkDelivered(nil)
	if calls.Load() != 1 {
		t.Error("nothing delivered: no call")
	}
}

func TestDeliveredJobsAreForgotten(t *testing.T) {
	jobs := makeJobs(t)
	KeepS = 0
	jobs.Add(aJob(state("done"), finishedAt(now()-10), func(j *Job) { j.Delivered = true }))
	jobs.Add(aJob(state("done"), finishedAt(now()-10))) // not delivered: stays
	if len(jobs.List("")) != 1 {
		t.Errorf("%d", len(jobs.List("")))
	}
}

func TestABrokenRegistryFileStartsEmpty(t *testing.T) {
	stateDir(t)
	_ = os.MkdirAll(filepath.Dir(paths.JobsFile()), 0o700)
	_ = os.WriteFile(paths.JobsFile(), []byte("[not json"), 0o600)
	if len(New(noop, nil).List("")) != 0 {
		t.Error("not empty")
	}
}

func TestRegistryKeepsUnknownKeysAndDropsBadEntries(t *testing.T) {
	stateDir(t)
	_ = os.MkdirAll(filepath.Dir(paths.JobsFile()), 0o700)
	_ = os.WriteFile(paths.JobsFile(), []byte(`[5, "x", {"no_id": 1}, {"id": ""},
	 {"id": "job-1", "conversation": "c", "state": "running", "started": 1.5, "future": {"a": [1, 2]}, "notified": true}]`), 0o600)
	jobs := New(noop, nil)
	list := jobs.List("")
	if len(list) != 1 || list[0].ID != "job-1" || !list[0].Wake || !list[0].Notified || list[0].Started != 1.5 {
		t.Fatalf("%+v", list)
	}
	jobs.Update("job-1", "", func(j *Job) { j.Problem = "p" })
	raw, _ := os.ReadFile(paths.JobsFile())
	var back []map[string]any
	if err := json.Unmarshal(raw, &back); err != nil || back[0]["future"] == nil || back[0]["problem"] != "p" || back[0]["notified"] != true {
		t.Errorf("%s", raw)
	}
}

// --- the report the agent gets --------------------------------------------------

func status(change ...func(*Status)) Status {
	s := Status{Started: 1000, Finished: 1125, State: "done", Output: "progress\n", OutputChars: 8, Result: "42"}
	for _, c := range change {
		c(&s)
	}
	return s
}

func TestReportOfAFinishedJob(t *testing.T) {
	job := aJob(state("done"), func(j *Job) { j.Started = 1000 }, finishedAt(1125))
	text := Report(job, status(), Finish{})
	for _, want := range []string{"Background job", "A long calculation", "finished successfully after 2 min",
		"Value of the last expression: 42", "progress", "Continue with the task"} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in %q", want, text)
		}
	}
	if !strings.HasPrefix(text, "Background job") {
		t.Error("prefix")
	}
}

func TestReportOfAFailedAndACancelledJob(t *testing.T) {
	at := func(f float64) func(*Job) { return func(j *Job) { j.Started = 1000; j.Finished = &f } }
	failed := Report(aJob(state("failed"), at(1010)),
		status(func(s *Status) { s.State, s.Error, s.Started, s.Finished = "failed", "MemoryError", 1000, 1010 }), Finish{})
	if !strings.Contains(failed, "failed after 10 s") || !strings.Contains(failed, "MemoryError") {
		t.Error(failed)
	}
	cancelled := Report(aJob(state("cancelled"), at(1010)), Status{}, Finish{})
	if !strings.Contains(cancelled, "cancelled by the user") || strings.Contains(cancelled, "Continue with the task") {
		t.Error(cancelled) // there is nothing to continue
	}
	lost := Report(aJob(state("lost"), at(1010)), status(func(s *Status) { s.State, s.Error = "lost", "" }), Finish{})
	if !strings.Contains(lost, "without finishing") || !strings.Contains(lost, "kernel is gone") {
		t.Error(lost)
	}
}

func TestReportClippedOutputAndExchangedFiles(t *testing.T) {
	text := Report(aJob(state("done"), func(j *Job) { j.Started = 1000 }, finishedAt(1005)),
		status(func(s *Status) { s.Output, s.OutputChars, s.Figures = strings.Repeat("x", 40), 200, []string{"f1.png"} }),
		Finish{Downloaded: []string{"data.csv"}, Notes: []string{"Two figures were not shown."}})
	for _, want := range []string{"(the last 40 of 200 characters)", "f1.png", "data.csv", "Two figures were not shown."} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q", want)
		}
	}
}

func TestReportKeepsTheEndOfLongOutput(t *testing.T) {
	output := "early\n" + strings.Repeat("x", ReportOutputChars+100) + "\nthe last line"
	text := Report(aJob(state("done"), func(j *Job) { j.Started = 1000 }, finishedAt(1005)),
		status(func(s *Status) { s.Output, s.OutputChars = output, 50000 }), Finish{})
	if !strings.Contains(text, "the last line") || strings.Contains(text, "early") {
		t.Error("end not kept")
	}
	if !strings.Contains(text, "(the last 8000 of 50000 characters)") {
		t.Error("count")
	}
	if !strings.HasSuffix(text, "tell the user what came out.") || len(text) >= 20000 { // agent MAX_ANSWER_CHARS
		t.Errorf("%d", len(text))
	}
}

// --- the jupyter_jobs tool --------------------------------------------------------

func TestInfoWithoutJobs(t *testing.T) {
	if got := makeJobs(t).Info("conv-1"); got != "This conversation has no background jobs." {
		t.Error(got)
	}
}

func TestInfoListsStatesAndReports(t *testing.T) {
	jobs := makeJobs(t)
	running := aJob()
	done := aJob(state("done"), finishedAt(now()), func(j *Job) { j.Report, j.Delivered = "It is finished.", true })
	jobs.Add(running)
	jobs.Add(done)
	// Without a working config the running job's log cannot be read; the line then just says its state and age.
	jobs.LoadConfig = func() (config.Config, error) { return config.Config{}, errors.New("no config") }
	lines := strings.Split(jobs.Info("conv-1"), "\n")
	if !strings.HasPrefix(lines[0], "- "+running.ID+" (A long calculation): running (1 min)") {
		t.Error(lines[0])
	}
	if !strings.HasPrefix(lines[1], "- "+done.ID) || !strings.Contains(lines[1], "its report was delivered") || len(lines) != 2 {
		t.Error(lines)
	}
}

func TestInfoShowsTheLatestOutputOfRunningJobs(t *testing.T) {
	jobs := makeJobs(t)
	b := &fakeBridge{log: "step 3\n"}
	jobs.Provider = &fakeProvider{bridge: b}
	jobs.LoadConfig = func() (config.Config, error) { return config.Config{}, nil }
	job := aJob(func(j *Job) { j.Problem = "slow" })
	jobs.Add(job)
	jobs.Add(aJob(state("failed"), finishedAt(now())))
	got := jobs.Info("conv-1")
	if !strings.Contains(got, "cannot check it: slow\n  Latest printed output:\nstep 3\n") ||
		!strings.Contains(got, "its report is on its way") || b.logChars != ProgressChars {
		t.Error(got)
	}
	b.log = "  \n"
	if got := jobs.Info("conv-1"); !strings.Contains(got, "\n  Nothing printed yet.") {
		t.Error(got)
	}
	b.logErr = &JupyterError{"server down"}
	if got := jobs.Info("conv-1"); !strings.Contains(got, "\n  Cannot read its output: server down") {
		t.Error(got)
	}
}

func TestFinishedStatesAndDurations(t *testing.T) {
	if !reflect.DeepEqual(Finished, []string{"done", "failed", "lost", "cancelled"}) {
		t.Error("Finished")
	}
	if Duration(0) != "0 s" || Duration(-5) != "0 s" || Duration(7200) != "2 h 0 min" || Duration(100000) != "1 d 3 h" ||
		Duration(59.9) != "59 s" || Duration(125) != "2 min" {
		t.Error("durations")
	}
	if !strings.HasPrefix(NewID(), "job-") || len(NewID()) != 10 || KeepS <= 86400 {
		t.Error("id")
	}
}

func TestThreadingLockProtectsTheRegistry(t *testing.T) {
	jobs := makeJobs(t)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); jobs.Add(aJob()) }()
	}
	wg.Wait()
	if len(jobs.List("")) != 8 {
		t.Errorf("%d", len(jobs.List("")))
	}
}

func TestStartJobRecordsTheJob(t *testing.T) {
	stateDir(t)
	var calls atomic.Int32
	jobs := New(func() { calls.Add(1) }, nil)
	res, err := jobs.StartJob(&fakeStarter{}, "conv-1", "print(1)", "Count")
	if err != nil {
		t.Fatal(err)
	}
	if res.Job.State != "running" || res.Job.Kernel != "k9" || res.Job.Server != "http://jupyter.test" || !res.Job.Wake ||
		res.Job.Folder != "ChemAssistent/conv-1" || !reflect.DeepEqual(res.Uploaded, []string{"a.csv"}) || calls.Load() != 1 {
		t.Errorf("%+v", res)
	}
	if got := jobs.List("conv-1"); len(got) != 1 || got[0].ID != res.Job.ID {
		t.Error("not recorded")
	}
	if _, err := jobs.StartJob(&fakeStarter{err: &JupyterError{"no kernel"}}, "conv-1", "x", "y"); err == nil || len(jobs.List("")) != 1 {
		t.Error("a failed start must leave no job")
	}
}
