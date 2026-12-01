package jobs

import (
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
)

// fakeBridge is the scripted Jupyter side.
type fakeBridge struct {
	mu        sync.Mutex
	status    Status
	statusErr error
	finish    Finish
	finishErr error
	cancelErr error
	log       string
	logErr    error
	logChars  int
	cancelled []string
	finished  []string
	polled    int
}

func (b *fakeBridge) JobStatus(id, kernel string) (Status, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.polled++
	return b.status, b.statusErr
}
func (b *fakeBridge) CancelJob(id string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.cancelled = append(b.cancelled, id)
	return b.cancelErr
}
func (b *fakeBridge) FinishJob(id string) (Finish, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.finished = append(b.finished, id)
	return b.finish, b.finishErr
}
func (b *fakeBridge) JobLog(id string, chars int) (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.logChars = chars
	return b.log, b.logErr
}
func (b *fakeBridge) set(f func(*fakeBridge)) { b.mu.Lock(); f(b); b.mu.Unlock() }

type fakeProvider struct {
	bridge *fakeBridge
	err    error
}

func (p *fakeProvider) Bridge(job Job, cfg config.Config) (Bridge, error) {
	if p.err != nil {
		return nil, p.err
	}
	return p.bridge, nil
}

type fakeStarter struct{ err error }

func (s *fakeStarter) Server() string { return "http://jupyter.test" }
func (s *fakeStarter) Folder() string { return "ChemAssistent/conv-1" }
func (s *fakeStarter) StartJob(id, code, purpose string) (Started, error) {
	if s.err != nil {
		return Started{}, s.err
	}
	return Started{Kernel: "k9", NotebookURL: "http://jupyter.test/lab/tree/jobs/" + id + ".ipynb", Uploaded: []string{"a.csv"}}, nil
}

func watched(t *testing.T) (*Jobs, *fakeBridge, *atomic.Int32) {
	t.Helper()
	stateDir(t)
	var calls atomic.Int32
	b := &fakeBridge{}
	jobs := New(func() { calls.Add(1) }, &fakeProvider{bridge: b})
	jobs.LoadConfig = func() (config.Config, error) { return config.Config{}, nil }
	return jobs, b, &calls
}

func get(t *testing.T, jobs *Jobs, id string) Job {
	t.Helper()
	for _, j := range jobs.List("") {
		if j.ID == id {
			return j
		}
	}
	t.Fatalf("no job %s", id)
	return Job{}
}

// TestWatcherFindsNothingWithoutRunningJobs: a done job is not looked at; the loop idles.
func TestWatcherFindsNothingWithoutRunningJobs(t *testing.T) {
	jobs, b, calls := watched(t)
	Poll = 50 * time.Millisecond
	jobs.Add(aJob(state("done"), finishedAt(now())))
	changed, err := jobs.CheckOnce()
	if changed || err != nil {
		t.Fatal(changed, err)
	}
	jobs.Start()
	time.Sleep(300 * time.Millisecond)
	jobs.Stop()
	if b.polled != 0 || calls.Load() != 0 {
		t.Errorf("polled %d, changes %d", b.polled, calls.Load())
	}
}

func TestWatcherEndsADoneJobOnce(t *testing.T) {
	jobs, b, calls := watched(t)
	job := aJob(func(j *Job) { j.Started = now() - 30 })
	jobs.Add(job)
	b.set(func(b *fakeBridge) {
		b.status = Status{State: "done", Output: "hi\n", Result: "7"}
		b.finish = Finish{Downloaded: []string{"r.csv"}}
	})
	changed, err := jobs.CheckOnce()
	if !changed || err != nil {
		t.Fatal(changed, err)
	}
	got := get(t, jobs, job.ID)
	if got.State != "done" || got.Finished == nil || got.Problem != "" || !got.Wake || got.Delivered {
		t.Errorf("%+v", got)
	}
	for _, want := range []string{"finished successfully", "hi", "Value of the last expression: 7", "r.csv"} {
		if !contains(got.Report, want) {
			t.Errorf("report lacks %q: %s", want, got.Report)
		}
	}
	if len(b.finished) != 1 {
		t.Error("finish_job")
	}
	// ended exactly once
	if changed, _ := jobs.CheckOnce(); changed || len(b.finished) != 1 {
		t.Error("ended twice")
	}
	_ = calls
}

func contains(s, sub string) bool { return strings.Contains(s, sub) }

func TestWatcherStillRunningClearsAProblem(t *testing.T) {
	jobs, b, _ := watched(t)
	job := aJob(func(j *Job) { j.Problem = "was down" })
	jobs.Add(job)
	b.set(func(b *fakeBridge) { b.status = Status{State: "running"} })
	if changed, _ := jobs.CheckOnce(); !changed || get(t, jobs, job.ID).Problem != "" || get(t, jobs, job.ID).State != "running" {
		t.Errorf("%+v", get(t, jobs, job.ID))
	}
	if changed, _ := jobs.CheckOnce(); changed {
		t.Error("no change expected")
	}
}

func TestWatcherRecordsAProblem(t *testing.T) {
	jobs, b, _ := watched(t)
	job := aJob()
	jobs.Add(job)
	b.set(func(b *fakeBridge) { b.statusErr = &JupyterError{"connection refused"} })
	if changed, _ := jobs.CheckOnce(); !changed || get(t, jobs, job.ID).Problem != "connection refused" {
		t.Errorf("%+v", get(t, jobs, job.ID))
	}
	if changed, _ := jobs.CheckOnce(); changed { // the same problem again: no change
		t.Error("changed twice")
	}
	// the provider's own errors (JupyterLab off, other server) are problems, too
	jobs.Provider = &fakeProvider{err: &JupyterError{"JupyterLab is off in the settings."}}
	if changed, _ := jobs.CheckOnce(); !changed || get(t, jobs, job.ID).Problem != "JupyterLab is off in the settings." {
		t.Errorf("%+v", get(t, jobs, job.ID))
	}
}

func TestWatcherConfigProblemForAllActiveJobs(t *testing.T) {
	jobs, _, _ := watched(t)
	one, two := aJob(), aJob(func(j *Job) { j.State = "cancelling" })
	jobs.Add(one)
	jobs.Add(two)
	jobs.LoadConfig = func() (config.Config, error) { return config.Config{}, errors.New("Set the password") }
	if changed, _ := jobs.CheckOnce(); !changed || get(t, jobs, one.ID).Problem != "Set the password" || get(t, jobs, two.ID).Problem != "Set the password" {
		t.Error("problems")
	}
	if changed, _ := jobs.CheckOnce(); changed {
		t.Error("changed twice")
	}
}

func TestWatcherBusyExchangeFolderWaits(t *testing.T) {
	jobs, b, _ := watched(t)
	job := aJob()
	jobs.Add(job)
	b.set(func(b *fakeBridge) { b.status = Status{State: "done"}; b.finishErr = ErrBusy })
	if changed, err := jobs.CheckOnce(); changed || err != nil || get(t, jobs, job.ID).State != "running" {
		t.Fatal("must wait")
	}
	b.set(func(b *fakeBridge) { b.finishErr = nil })
	if changed, _ := jobs.CheckOnce(); !changed || get(t, jobs, job.ID).State != "done" {
		t.Error("next round")
	}
}

func TestWatcherLostAndFailed(t *testing.T) {
	jobs, b, _ := watched(t)
	lost, failed := aJob(), aJob()
	jobs.Add(lost)
	b.set(func(b *fakeBridge) { b.status = Status{State: "lost", Error: "kernel died"} })
	jobs.CheckOnce()
	if g := get(t, jobs, lost.ID); g.State != "lost" || !contains(g.Report, "kernel died") {
		t.Errorf("%+v", g)
	}
	jobs.Add(failed)
	b.set(func(b *fakeBridge) { b.status = Status{State: "failed", Error: "ZeroDivisionError"} })
	jobs.CheckOnce()
	if g := get(t, jobs, failed.ID); g.State != "failed" || !contains(g.Report, "ZeroDivisionError") {
		t.Errorf("%+v", g)
	}
}

func TestCancelMarksAndTheWatcherShutsTheKernelDown(t *testing.T) {
	jobs, b, calls := watched(t)
	job := aJob()
	jobs.Add(job)
	if !jobs.Cancel(job.ID) || calls.Load() != 1 {
		t.Fatal("cancel")
	}
	if g := get(t, jobs, job.ID); g.State != "cancelling" || g.Wake {
		t.Errorf("%+v", g)
	}
	if jobs.Cancel(job.ID) || jobs.Cancel("job-none") { // already cancelling / unknown
		t.Error("second cancel")
	}
	b.set(func(b *fakeBridge) { b.status = Status{State: "running"} })
	if changed, _ := jobs.CheckOnce(); !changed {
		t.Fatal("not ended")
	}
	g := get(t, jobs, job.ID)
	if g.State != "cancelled" || g.Wake || !g.Stopped || len(b.cancelled) != 1 || !contains(g.Report, "cancelled by the user") {
		t.Errorf("%+v", g)
	}
}

// A cancel that came too late reports the real outcome.
func TestCancelTooLateReportsTheOutcome(t *testing.T) {
	jobs, b, _ := watched(t)
	job := aJob()
	jobs.Add(job)
	jobs.Cancel(job.ID)
	b.set(func(b *fakeBridge) { b.status = Status{State: "done", Result: "1"} })
	jobs.CheckOnce()
	if g := get(t, jobs, job.ID); g.State != "done" || len(b.cancelled) != 0 || g.Wake {
		t.Errorf("%+v", g)
	}
}

// Once a round stopped the job and had to wait, the later "failed" is the cancel's doing.
func TestStoppedJobStaysCancelledAfterWaiting(t *testing.T) {
	jobs, b, _ := watched(t)
	job := aJob()
	jobs.Add(job)
	jobs.Cancel(job.ID)
	b.set(func(b *fakeBridge) { b.status = Status{State: "running"}; b.finishErr = ErrBusy })
	if changed, _ := jobs.CheckOnce(); changed {
		t.Fatal("waits")
	}
	if !get(t, jobs, job.ID).Stopped {
		t.Fatal("not stopped")
	}
	b.set(func(b *fakeBridge) { b.status = Status{State: "failed", Error: "KeyboardInterrupt"}; b.finishErr = nil })
	jobs.CheckOnce()
	if g := get(t, jobs, job.ID); g.State != "cancelled" || contains(g.Report, "KeyboardInterrupt") {
		t.Errorf("%+v", g)
	}
}

func TestUnexpectedErrorsAreReturned(t *testing.T) {
	jobs, b, _ := watched(t)
	jobs.Add(aJob())
	b.set(func(b *fakeBridge) { b.statusErr = errors.New("boom") })
	if _, err := jobs.CheckOnce(); err == nil {
		t.Error("lost an unexpected error")
	}
}

func TestStartGuardStopAndWake(t *testing.T) {
	jobs, b, calls := watched(t)
	Poll = time.Hour
	job := aJob()
	jobs.Add(job)
	b.set(func(b *fakeBridge) { b.status = Status{State: "running"} })
	jobs.Start()
	jobs.Start() // one watcher only
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		b.mu.Lock()
		n := b.polled
		b.mu.Unlock()
		if n >= 1 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	b.mu.Lock()
	first := b.polled
	b.mu.Unlock()
	if first != 1 {
		t.Fatalf("first round: %d polls", first)
	}
	// Cancel wakes the watcher before the (one hour) poll is over.
	jobs.Cancel(job.ID)
	for time.Now().Before(deadline.Add(2 * time.Second)) {
		if get(t, jobs, job.ID).State == "cancelled" {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if get(t, jobs, job.ID).State != "cancelled" {
		t.Fatalf("not woken: %+v", get(t, jobs, job.ID))
	}
	b.mu.Lock()
	n := b.polled
	b.mu.Unlock()
	if n != 2 {
		t.Errorf("%d polls: a second watcher?", n)
	}
	// The cancel and the end. The watcher saves "cancelled" before it calls
	// OnChange, so the second call may come a moment after the state.
	for end := time.Now().Add(2 * time.Second); calls.Load() < 2 && time.Now().Before(end); {
		time.Sleep(5 * time.Millisecond)
	}
	if calls.Load() < 2 {
		t.Errorf("%d changes", calls.Load())
	}
	jobs.Stop()
	jobs.Stop()
	jobs.Start() // may start again
	jobs.Stop()
}
