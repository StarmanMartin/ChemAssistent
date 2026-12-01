package jupyter

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
	"github.com/StarmanMartin/ChemAssistent/go/internal/jobs"
)

// The live tests need a Jupyter server: CHEMASSISTENT_JUPYTER=1, CHEMASSISTENT_JUPYTER_URL and
// CHEMASSISTENT_JUPYTER_TOKEN_FILE (the token in a file; it is never printed). Every test works in a
// folder of its own below go-tests/ and removes it and its sessions again.

type live struct {
	t      *testing.T
	cfg    config.Config
	folder string // jupyter_folder of this test
	ctx    context.Context
}

func liveSetup(t *testing.T) *live {
	t.Helper()
	if os.Getenv("CHEMASSISTENT_JUPYTER") != "1" {
		t.Skip("set CHEMASSISTENT_JUPYTER=1 (+ _URL, _TOKEN_FILE) for the live tests")
	}
	url := os.Getenv("CHEMASSISTENT_JUPYTER_URL")
	file := os.Getenv("CHEMASSISTENT_JUPYTER_TOKEN_FILE")
	if url == "" || file == "" {
		t.Skip("CHEMASSISTENT_JUPYTER_URL and CHEMASSISTENT_JUPYTER_TOKEN_FILE are needed")
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	token := strings.TrimSpace(string(raw))
	name := strings.NewReplacer("/", "-", " ", "-").Replace(t.Name())
	l := &live{t: t, ctx: context.Background(), folder: fmt.Sprintf("go-tests/%s-%d", name, time.Now().UnixNano())}
	l.cfg = config.Config{JupyterURL: url, JupyterToken: token, JupyterFolder: l.folder, JupyterVerifyTLS: true}
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("APPDATA", t.TempDir())
	t.Setenv("LOCALAPPDATA", t.TempDir())
	t.Cleanup(func() { l.cleanup() })
	return l
}

func (l *live) client() *Client { return NewClient(OptionsFrom(l.cfg)) }

// cleanup shuts down every session below the test's folder and deletes the folder.
func (l *live) cleanup() {
	c := l.client()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	raw, err := c.Request(ctx, "GET", "api/sessions", nil, nil, false)
	if err == nil {
		var sessions []struct{ ID, Path string }
		_ = json.Unmarshal(raw, &sessions)
		for _, s := range sessions {
			if strings.HasPrefix(s.Path, l.folder+"/") {
				_, _ = c.Request(ctx, "DELETE", "api/sessions/"+s.ID, nil, nil, true)
			}
		}
	}
	_ = c.Delete(ctx, l.folder)
}

func (l *live) sessions() []string {
	raw, err := l.client().Request(l.ctx, "GET", "api/sessions", nil, nil, false)
	if err != nil {
		l.t.Fatal(err)
	}
	var sessions []struct{ Path string }
	_ = json.Unmarshal(raw, &sessions)
	var out []string
	for _, s := range sessions {
		if strings.HasPrefix(s.Path, l.folder+"/") {
			out = append(out, s.Path)
		}
	}
	return out
}

func (l *live) bridge(id string) *Bridge {
	return NewBridge(l.cfg, id, filepath.Join(l.t.TempDir(), "exchange", id))
}

func (l *live) jobs(bridge *Bridge) *jobs.Jobs {
	p := NewProvider()
	p.LocalDir = func(string) string { return bridge.LocalDir() }
	j := jobs.New(func() {}, p)
	j.LoadConfig = func() (config.Config, error) { return l.cfg, nil }
	return j
}

func waitJob(t *testing.T, j *jobs.Jobs, id string) jobs.Job {
	t.Helper()
	deadline := time.Now().Add(90 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := j.CheckOnce(); err != nil {
			t.Fatal(err)
		}
		for _, job := range j.List("") {
			if job.ID == id && job.IsFinished() {
				return job
			}
		}
		time.Sleep(300 * time.Millisecond)
	}
	t.Fatalf("%s did not end", id)
	return jobs.Job{}
}

func waitStatus(t *testing.T, b *Bridge, job jobs.Job, state string) {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		if st, err := b.JobStatus(job.ID, job.Kernel); err == nil && st.State == state {
			return
		}
		time.Sleep(300 * time.Millisecond)
	}
	t.Fatalf("the state file never said %s", state)
}

func startJob(t *testing.T, j *jobs.Jobs, b *Bridge, code, purpose string) jobs.Job {
	t.Helper()
	res, err := j.StartJob(b, "conv", code, purpose)
	if err != nil {
		t.Fatal(err)
	}
	return res.Job
}

func waitKernelGone(t *testing.T, l *live, kernel string) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if _, exists, err := l.client().KernelState(l.ctx, kernel); err == nil && !exists {
			return
		}
		time.Sleep(300 * time.Millisecond)
	}
	t.Fatal("the kernel still runs")
}

func TestLiveTestAndContents(t *testing.T) {
	l := liveSetup(t)
	c := l.client()
	text, err := c.Test(l.ctx)
	if err != nil || !strings.HasPrefix(text, "Connected to Jupyter Server ") {
		t.Fatalf("%q %v", text, err)
	}
	if err := c.EnsureDir(l.ctx, l.folder+"/a b/c"); err != nil {
		t.Fatal(err)
	}
	data := []byte{0, 1, 2, 250, 'x'}
	if _, err := c.Upload(l.ctx, l.folder+"/a b/c/file ä.bin", data); err != nil {
		t.Fatal(err)
	}
	files, err := c.Files(l.ctx, l.folder)
	if err != nil || len(files) != 1 || files["a b/c/file ä.bin"].Size != 5 {
		t.Fatalf("%+v %v", files, err)
	}
	got, err := c.Download(l.ctx, l.folder+"/a b/c/file ä.bin")
	if err != nil || string(got) != string(data) {
		t.Fatalf("%v %v", got, err)
	}
	if _, err := c.Download(l.ctx, l.folder+"/none"); err == nil {
		t.Fatal("expected an error")
	}
	bad := NewClient(Options{URL: l.cfg.JupyterURL, Token: "wrong-token", VerifyTLS: true})
	if _, err := bad.Test(l.ctx); err == nil || !strings.Contains(err.Error(), "refused the request") {
		t.Fatalf("wrong token: %v", err)
	}
}

func TestLiveRunSyncsAndRecordsTheCell(t *testing.T) {
	l := liveSetup(t)
	b := l.bridge("conv-run")
	_ = os.MkdirAll(b.LocalDir(), 0o755)
	_ = os.WriteFile(filepath.Join(b.LocalDir(), "input.txt"), []byte("21"), 0o644)
	out, err := b.Run(l.ctx, "n = int((exchange / 'input.txt').read_text())\n(exchange / 'double.txt').write_text(str(2 * n))\nn", "double it", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if !out.OK || out.Result != "21" || strings.Join(out.Uploaded, ",") != "input.txt" || strings.Join(out.Downloaded, ",") != "double.txt" {
		t.Fatalf("%+v", out)
	}
	if data, _ := os.ReadFile(filepath.Join(b.LocalDir(), "double.txt")); string(data) != "42" {
		t.Fatalf("double.txt %q", data)
	}
	raw, _ := b.Client.ReadNotebook(l.ctx, b.Notebook())
	var nb struct {
		Cells []struct {
			Source   string
			Metadata struct{ Chemassistent struct{ Purpose string } }
		}
	}
	_ = json.Unmarshal(raw, &nb)
	last := nb.Cells[len(nb.Cells)-1]
	if len(nb.Cells) != 3 || !strings.HasPrefix(last.Source, "n = int(") || last.Metadata.Chemassistent.Purpose != "double it" {
		t.Fatalf("notebook: %s", raw)
	}
	again, err := b.Run(l.ctx, "n + 1", "", time.Minute)
	if err != nil || again.Result != "22" || len(again.Uploaded) != 0 || again.NewKernel {
		t.Fatalf("%+v %v", again, err)
	}
	// An error comes back as text, the kernel lives on.
	bad, _ := b.Run(l.ctx, "1/0", "", time.Minute)
	if bad.OK || !strings.Contains(bad.Error, "ZeroDivisionError") {
		t.Fatalf("%+v", bad)
	}
	// A figure.
	fig, _ := b.Run(l.ctx, "from IPython.display import Image, display\nimport base64\ndisplay(Image(data=base64.b64decode('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR4nGNgYGD4DwABBAEAHj2cLgAAAABJRU5ErkJggg=='), format='png'))", "", time.Minute)
	if !fig.OK || len(fig.Images) != 1 || !strings.HasPrefix(fig.Images[0], "iVBOR") {
		t.Fatalf("%+v", fig)
	}
	// Close shuts the kernel down (headless end of a conversation).
	if len(l.sessions()) != 1 {
		t.Fatalf("sessions: %v", l.sessions())
	}
	if err := b.Close(l.ctx); err != nil || len(l.sessions()) != 0 {
		t.Fatalf("close: %v %v", err, l.sessions())
	}
	// A resumed conversation: variables are gone, the notebook has runs.
	resumed := NewBridge(l.cfg, "conv-run", b.LocalDir())
	res, err := resumed.Run(l.ctx, "'n' in globals()", "", time.Minute)
	if err != nil || !res.NewKernel || res.Result != "False" {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestLiveTimeoutCancelAndRestart(t *testing.T) {
	l := liveSetup(t)
	c := l.client()
	kernel, err := c.Session(l.ctx, l.folder+"/k.ipynb")
	if err != nil {
		t.Fatal(err)
	}
	out, _ := c.Execute(l.ctx, kernel, "x = 5\nwhile True: pass", ExecuteOptions{Timeout: 2 * time.Second})
	if out.OK || out.Unresponsive || !strings.HasPrefix(out.Error, "Stopped after 2 s (execution_timeout).\n") || !strings.Contains(out.Error, "KeyboardInterrupt") {
		t.Fatalf("%+v", out)
	}
	if res, _ := c.Execute(l.ctx, kernel, "x", ExecuteOptions{}); res.Result != "5" {
		t.Fatalf("the kernel lost its state: %+v", res)
	}
	ctx, cancel := context.WithCancel(l.ctx)
	go func() { time.Sleep(time.Second); cancel() }()
	out, _ = c.Execute(ctx, kernel, "import time\nwhile True: time.sleep(0.05)", ExecuteOptions{Timeout: time.Minute})
	if out.OK || out.Interrupted != "Cancelled by the user." {
		t.Fatalf("%+v", out)
	}
	// A kernel that ignores the interrupt: unresponsive, then Restart.
	out, _ = c.Execute(l.ctx, kernel, "import signal, time\nsignal.signal(signal.SIGINT, signal.SIG_IGN)\ntime.sleep(60)",
		ExecuteOptions{Timeout: time.Second, Grace: 2 * time.Second})
	if out.OK || !out.Unresponsive {
		t.Fatalf("%+v", out)
	}
	if err := c.Restart(l.ctx, kernel); err != nil {
		t.Fatal(err)
	}
	if res, _ := c.Execute(l.ctx, kernel, "'x' in globals()", ExecuteOptions{}); res.Result != "False" {
		t.Fatalf("after the restart: %+v", res)
	}
	if err := c.Shutdown(l.ctx, kernel); err != nil {
		t.Fatal(err)
	}
	waitKernelGone(t, l, kernel)
}

func TestLiveSilentCredentialsStayOutOfTheHistory(t *testing.T) {
	l := liveSetup(t)
	c := l.client()
	kernel, _ := c.Session(l.ctx, l.folder+"/s.ipynb")
	out, err := c.Execute(l.ctx, kernel, "_ca_secret = 'hunter2'\n", ExecuteOptions{Silent: true, UserExpressions: map[string]string{"len": "len(_ca_secret)"}})
	if err != nil || !out.OK || out.UserExpressions["len"].Text() != "7" {
		t.Fatalf("%+v %v", out, err)
	}
	res, _ := c.Execute(l.ctx, kernel, "any(('hunter' + '2') in h for h in _ih)", ExecuteOptions{})
	if res.Result != "False" {
		t.Fatalf("a silent request reached the history: %+v", res)
	}
}

func TestLiveAnswersBusyKernel(t *testing.T) {
	l := liveSetup(t)
	b := l.bridge("conv-probe")
	j := l.jobs(b)
	job := startJob(t, j, b, "import time\ntime.sleep(120)", "sleep")
	waitStatus(t, b, job, "running")
	if ok, err := b.Client.Answers(l.ctx, job.Kernel, 3*time.Second); err != nil || ok {
		t.Fatalf("a busy kernel answered: %v %v", ok, err)
	}
	_ = b.ensureNotebook(l.ctx)
	idle, _ := b.Client.Session(l.ctx, b.Notebook()) // the conversation's own, idle kernel
	if ok, err := b.Client.Answers(l.ctx, idle, 30*time.Second); err != nil || !ok {
		t.Fatalf("an idle kernel did not answer: %v %v", ok, err)
	}
	j.Cancel(job.ID)
	if ended := waitJob(t, j, job.ID); ended.State != "cancelled" {
		t.Fatalf("%s", ended.State)
	}
}

func TestLiveJobReportsValueOutputAndFiles(t *testing.T) {
	l := liveSetup(t)
	b := l.bridge("conv-job")
	j := l.jobs(b)
	_ = os.MkdirAll(b.LocalDir(), 0o755)
	_ = os.WriteFile(filepath.Join(b.LocalDir(), "n.txt"), []byte("7"), 0o644)
	job := startJob(t, j, b, "n = int((exchange / 'n.txt').read_text())\nprint('squaring', n)\n(exchange / 'square.txt').write_text(str(n * n))\nn * n", "square it")
	ended := waitJob(t, j, job.ID)
	if ended.State != "done" || !ended.Wake || ended.Delivered {
		t.Fatalf("%+v", ended)
	}
	for _, want := range []string{"Value of the last expression: 49", "squaring 7", "square.txt"} {
		if !strings.Contains(ended.Report, want) {
			t.Errorf("report lacks %q:\n%s", want, ended.Report)
		}
	}
	if data, _ := os.ReadFile(filepath.Join(b.LocalDir(), "square.txt")); string(data) != "49" {
		t.Fatalf("square.txt %q", data)
	}
	if _, exists, _ := l.client().KernelState(l.ctx, job.Kernel); exists {
		t.Fatal("the kernel was not shut down")
	}
	if _, err := os.Stat(filepath.Join(b.LocalDir(), JobsFolder)); err == nil {
		t.Fatal("the job's own files were synced")
	}
	// The job's log is readable (jupyter_jobs) until it is gone.
	if tail, err := b.JobLog(job.ID, 100); err != nil || !strings.Contains(tail, "squaring 7") {
		t.Fatalf("log %q %v", tail, err)
	}
}

func TestLiveFailedJobTracebackStartsInItsCode(t *testing.T) {
	l := liveSetup(t)
	b := l.bridge("conv-fail")
	j := l.jobs(b)
	job := startJob(t, j, b, "def f():\n    return 1 / 0\nf()", "divide")
	ended := waitJob(t, j, job.ID)
	if ended.State != "failed" || !strings.Contains(ended.Report, "ZeroDivisionError") || strings.Contains(ended.Report, "interactiveshell") {
		t.Fatalf("%s\n%s", ended.State, ended.Report)
	}
}

func TestLiveKilledKernelMakesTheJobLost(t *testing.T) {
	l := liveSetup(t)
	old := JobProbe
	JobProbe = 0
	t.Cleanup(func() { JobProbe = old })
	b := l.bridge("conv-lost")
	j := l.jobs(b)
	job := startJob(t, j, b, "import os, time\nprint(os.getpid(), flush=True)\ntime.sleep(120)", "sleep")
	waitStatus(t, b, job, "running")
	var pid int
	deadline := time.Now().Add(30 * time.Second)
	for pid == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the job printed nothing")
		}
		tail, _ := b.JobLog(job.ID, 100)
		if fields := strings.Fields(tail); len(fields) > 0 {
			pid, _ = strconv.Atoi(fields[0])
		} else {
			time.Sleep(300 * time.Millisecond)
		}
	}
	proc, err := os.FindProcess(pid) // the server runs on this machine
	if err != nil || proc.Kill() != nil {
		t.Skip("cannot kill the kernel's process (the server is not on this machine?)")
	}
	ended := waitJob(t, j, job.ID)
	if ended.State != "lost" || !strings.Contains(ended.Report, "ran out of memory") {
		t.Fatalf("%s\n%s", ended.State, ended.Report)
	}
}

func TestLiveKernelShutDownEndsTheJob(t *testing.T) {
	l := liveSetup(t)
	b := l.bridge("conv-shut")
	j := l.jobs(b)
	job := startJob(t, j, b, "import time\ntime.sleep(120)", "sleep")
	waitStatus(t, b, job, "running")
	if err := b.Client.Shutdown(l.ctx, job.Kernel); err != nil {
		t.Fatal(err)
	}
	if ended := waitJob(t, j, job.ID); ended.State != "failed" && ended.State != "lost" {
		t.Fatalf("%s", ended.State)
	}
}

func TestLiveCancelIsFinishedByTheWatcherAfterARestart(t *testing.T) {
	l := liveSetup(t)
	b := l.bridge("conv-cancel")
	j := l.jobs(b)
	job := startJob(t, j, b, "import time\ntime.sleep(120)", "sleep")
	waitStatus(t, b, job, "running")
	if !j.Cancel(job.ID) || j.Cancel(job.ID) {
		t.Fatal("cancel must work exactly once")
	}
	restarted := l.jobs(b) // the app quit before the watcher shut the kernel down
	ended := waitJob(t, restarted, job.ID)
	if ended.State != "cancelled" || ended.Wake || !strings.Contains(ended.Report, "cancelled by the user") {
		t.Fatalf("%+v", ended)
	}
	waitKernelGone(t, l, job.Kernel)
}

func TestLiveCancelAfterTheJobEndedReportsItsOutcome(t *testing.T) {
	l := liveSetup(t)
	b := l.bridge("conv-late")
	j := l.jobs(b)
	job := startJob(t, j, b, "6 * 7", "multiply")
	waitStatus(t, b, job, "done")
	if !j.Cancel(job.ID) {
		t.Fatal("cancel")
	}
	ended := waitJob(t, j, job.ID)
	if ended.State != "done" || !strings.Contains(ended.Report, "Value of the last expression: 42") || ended.Wake {
		t.Fatalf("%+v", ended)
	}
}

func TestLiveCancelWhileTheFolderIsBusyStaysCancelled(t *testing.T) {
	l := liveSetup(t)
	oldWait := FinishWait
	FinishWait = 300 * time.Millisecond
	t.Cleanup(func() { FinishWait = oldWait })
	b := l.bridge("conv-busy")
	j := l.jobs(b)
	job := startJob(t, j, b, "import time\ntime.sleep(120)", "sleep")
	waitStatus(t, b, job, "running")
	j.Cancel(job.ID)
	b.Lock.Lock() // a long execute_jupyter run holds the folder (the watcher's bridge shares the lock)
	if changed, err := j.CheckOnce(); err != nil || changed {
		t.Fatalf("%v %v", changed, err)
	}
	waitKernelGone(t, l, job.Kernel)
	if changed, err := j.CheckOnce(); err != nil || changed {
		t.Fatalf("still waiting: %v %v", changed, err)
	}
	if got := j.List("")[0].State; got != "cancelling" {
		t.Fatalf("state %s", got)
	}
	b.Lock.Unlock()
	ended := waitJob(t, j, job.ID)
	if ended.State != "cancelled" || strings.Contains(ended.Report, "Continue with the task") {
		t.Fatalf("%+v", ended)
	}
}

func TestLiveRestartedAppPicksUpRunningJobs(t *testing.T) {
	l := liveSetup(t)
	b := l.bridge("conv-restart")
	first := l.jobs(b)
	job := startJob(t, first, b, "import time\ntime.sleep(2)\n'slept'", "nap")
	restarted := l.jobs(b) // reads jobs.json
	ended := waitJob(t, restarted, job.ID)
	if ended.State != "done" || !strings.Contains(ended.Report, "'slept'") {
		t.Fatalf("%+v", ended)
	}
}

func TestLiveAnotherServerIsAProblemNotAnEnd(t *testing.T) {
	l := liveSetup(t)
	b := l.bridge("conv-other")
	j := l.jobs(b)
	job := startJob(t, j, b, "import time\ntime.sleep(120)", "sleep")
	good := l.cfg
	l.cfg.JupyterURL = "http://127.0.0.1:9/lab?token=x"
	if changed, err := j.CheckOnce(); err != nil || !changed {
		t.Fatalf("%v %v", changed, err)
	}
	listed := j.List("")[0]
	if listed.State != "running" || !strings.Contains(listed.Problem, "another JupyterLab") {
		t.Fatalf("%+v", listed)
	}
	l.cfg = good
	j.Cancel(job.ID)
	if ended := waitJob(t, j, job.ID); ended.State != "cancelled" || ended.Problem != "" {
		t.Fatalf("%+v", ended)
	}
}

func TestLivePasswordLogin(t *testing.T) {
	url, password := os.Getenv("CHEMASSISTENT_JUPYTER_PW_URL"), os.Getenv("CHEMASSISTENT_JUPYTER_PW")
	if os.Getenv("CHEMASSISTENT_JUPYTER") != "1" || url == "" || password == "" {
		t.Skip("set CHEMASSISTENT_JUPYTER_PW_URL and CHEMASSISTENT_JUPYTER_PW (a server with a password and no token)")
	}
	ctx := context.Background()
	folder := fmt.Sprintf("go-tests/pw-%d", time.Now().UnixNano())
	c := NewClient(Options{URL: url, Password: password, VerifyTLS: true})
	t.Cleanup(func() {
		_ = c.CloseSession(ctx, folder+"/analysis.ipynb")
		_ = c.Delete(ctx, folder)
	})
	if _, err := NewClient(Options{URL: url, Password: "wrong", VerifyTLS: true}).Test(ctx); err == nil ||
		!strings.Contains(err.Error(), "check the password in the settings.") {
		t.Fatalf("wrong password: %v", err)
	}
	if _, err := c.Test(ctx); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{JupyterURL: url, JupyterPassword: password, JupyterFolder: folder, JupyterVerifyTLS: true}
	b := NewBridge(cfg, "conv", filepath.Join(t.TempDir(), "exchange"))
	_ = os.MkdirAll(b.LocalDir(), 0o755)
	_ = os.WriteFile(filepath.Join(b.LocalDir(), "in.txt"), []byte("abc"), 0o644)
	out, err := b.Run(ctx, "(exchange / 'in.txt').read_text().upper()", "pw", time.Minute)
	if err != nil || out.Result != "'ABC'" {
		t.Fatalf("%+v %v", out, err)
	}
}
