package jobs

import (
	"errors"
	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
	"log/slog"
	"time"
)

// Start begins the watcher (one goroutine: it alone ends jobs); a second call does nothing.
func (j *Jobs) Start() {
	j.wmu.Lock()
	defer j.wmu.Unlock()
	if j.watching {
		return
	}
	j.watching = true
	j.stop, j.done = make(chan struct{}), make(chan struct{})
	go j.watch(j.stop, j.done)
}

// Stop ends the watcher and waits for its current round (tests, shutdown); Start may be called again.
func (j *Jobs) Stop() {
	j.wmu.Lock()
	if !j.watching {
		j.wmu.Unlock()
		return
	}
	stop, done := j.stop, j.done
	j.watching = false
	j.wmu.Unlock()
	close(stop)
	<-done
}

// Wake makes the watcher check at once.
func (j *Jobs) Wake() {
	select {
	case j.wakeup <- struct{}{}:
	default:
	}
}

func (j *Jobs) watch(stop <-chan struct{}, done chan<- struct{}) {
	defer close(done)
	for {
		changed, err := j.CheckOnce()
		if err != nil { // the watcher must keep running
			slog.Error("Checking the background jobs failed", "error", err)
		}
		if changed {
			j.changed()
		}
		timer := time.NewTimer(Poll)
		select {
		case <-stop:
			timer.Stop()
			return
		case <-j.wakeup:
		case <-timer.C:
		}
		timer.Stop()
	}
}

// CheckOnce is one round over the active jobs; true if something changed. Only the watcher
// calls it (tests call it directly).
func (j *Jobs) CheckOnce() (bool, error) {
	var active []Job
	for _, job := range j.List("") {
		if job.Active() {
			active = append(active, job)
		}
	}
	if len(active) == 0 {
		return false, nil
	}
	changed := false
	cfg, err := j.LoadConfig()
	if err != nil {
		for _, job := range active {
			text := err.Error()
			if job.Problem != text && j.Update(job.ID, "", func(x *Job) { x.Problem = text }) {
				changed = true
			}
		}
		return changed, nil
	}
	for _, job := range active {
		problem, updated, err := j.checkJob(job, cfg)
		changed = changed || updated
		if err != nil {
			return changed, err
		}
		if problem == nil {
			continue
		}
		if job.Problem != *problem && j.Update(job.ID, job.State, func(x *Job) { x.Problem = *problem }) {
			changed = true
		}
	}
	return changed, nil
}

// checkJob checks one job. It returns the problem text to record (nil: skip the problem update,
// the job was finished or must wait), whether it changed the registry, and an unexpected error.
func (j *Jobs) checkJob(job Job, cfg config.Config) (problem *string, changed bool, err error) {
	empty := ""
	fail := func(err error) (*string, bool, error) {
		var jerr *JupyterError
		if errors.As(err, &jerr) {
			text := jerr.Error()
			return &text, false, nil
		}
		return nil, false, err
	}
	if j.Provider == nil {
		return fail(&JupyterError{"JupyterLab is off in the settings."})
	}
	bridge, err := j.Provider.Bridge(job, cfg)
	if err != nil {
		return fail(err)
	}
	status, err := bridge.JobStatus(job.ID, job.Kernel)
	if err != nil {
		return fail(err)
	}
	seen := status.State
	state := ""
	// A cancel that came too late reports the real outcome; but once a round stopped the job (and
	// then had to wait for the exchange folder), its "failed" or "lost" is the cancel's doing.
	if job.State == "cancelling" && (job.Stopped || (seen != "done" && seen != "failed")) {
		if err := bridge.CancelJob(job.ID); err != nil {
			return fail(err)
		}
		if !job.Stopped {
			j.Update(job.ID, "cancelling", func(x *Job) { x.Stopped = true })
		}
		state, status = "cancelled", Status{}
	} else if seen == "done" || seen == "failed" || seen == "lost" {
		state = seen
	}
	if state == "" {
		return &empty, false, nil
	}
	finish, err := bridge.FinishJob(job.ID)
	if errors.Is(err, ErrBusy) {
		return nil, false, nil // a run holds the exchange folder; next round
	}
	if err != nil {
		return fail(err)
	}
	listed := job.State
	end := nowSeconds()
	job.State, job.Finished = state, &end
	// Only from the state seen above: a cancel meanwhile is handled next round.
	text := Report(job, status, finish)
	if j.Update(job.ID, listed, func(x *Job) { x.State, x.Finished, x.Report, x.Problem = state, &end, text, "" }) {
		slog.Info("Background job ended", "id", job.ID, "state", state)
		return nil, true, nil
	}
	return nil, false, nil
}
