package jupyter

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
	"github.com/StarmanMartin/ChemAssistent/go/internal/jobs"
)

func TestSplitURL(t *testing.T) {
	cases := []struct{ in, base, token string }{
		{"http://h:8888/lab?token=abc", "http://h:8888", "abc"},
		{"http://h:8888/", "http://h:8888", ""},
		{"https://hub.example/user/ann/lab/tree/x?token=t", "https://hub.example/user/ann", "t"},
		{"http://h:8888/notebooks/a.ipynb", "http://h:8888", ""},
		{"http://h/login?next=%2Flab", "http://h", ""},
		{"http://h/labs", "http://h/labs", ""},
		{"  http://h:1/jupyter/  ", "http://h:1/jupyter", ""},
		{"http://u:p@h:2/lab", "http://u:p@h:2", ""},
	}
	for _, c := range cases {
		base, token := SplitURL(c.in)
		if base != c.base || token != c.token {
			t.Errorf("SplitURL(%q) = %q, %q; want %q, %q", c.in, base, token, c.base, c.token)
		}
	}
}

func TestQuotePath(t *testing.T) {
	if got := quotePath("/A B/ä&c/d.ipynb/"); got != "A%20B/%C3%A4%26c/d.ipynb" {
		t.Errorf("quotePath = %q", got)
	}
}

func TestCollector(t *testing.T) {
	frame := func(parent, kind string, content any) []byte {
		raw, _ := json.Marshal(content)
		out, _ := json.Marshal(Message{Header: Header{MsgType: kind}, ParentHeader: mustJSON(map[string]any{"msg_id": parent}), Content: raw})
		return out
	}
	c := NewCollector("me")
	feed := func(parent, kind string, content any) {
		t.Helper()
		if err := c.Feed(frame(parent, kind, content)); err != nil {
			t.Fatal(err)
		}
	}
	feed("other", "stream", map[string]any{"name": "stdout", "text": "ignored"})
	feed("me", "stream", map[string]any{"name": "stdout", "text": "a\n"})
	feed("me", "display_data", map[string]any{"data": map[string]any{"text/plain": "<Fig>", "image/png": "AB\nCD"}})
	feed("me", "display_data", map[string]any{"data": map[string]any{"text/plain": "shown"}})
	feed("me", "execute_result", map[string]any{"data": map[string]any{"text/plain": "42"}, "execution_count": 3})
	feed("me", "status", map[string]any{"execution_state": "idle"})
	if c.Done() {
		t.Fatal("done before the reply")
	}
	feed("me", "execute_reply", map[string]any{"status": "ok", "execution_count": 3, "user_expressions": map[string]any{
		"x": map[string]any{"status": "ok", "data": map[string]any{"text/plain": "'v'"}}}})
	if !c.Done() {
		t.Fatal("not done")
	}
	out := c.Finish("")
	if !out.OK || out.Stdout != "a\nshown\n" || out.Result != "42" || !out.HasResult || len(out.Images) != 1 || out.Images[0] != "ABCD" {
		t.Fatalf("outcome: %+v", out)
	}
	if out.ExecutionCount == nil || *out.ExecutionCount != 3 || out.UserExpressions["x"].Text() != "'v'" || len(out.Outputs) != 4 {
		t.Fatalf("outcome: %+v", out)
	}
}

func TestCollectorErrorAndClear(t *testing.T) {
	c := NewCollector("m")
	for _, f := range []struct {
		kind    string
		content any
	}{
		{"stream", map[string]any{"text": "before"}},
		{"clear_output", map[string]any{}},
		{"error", map[string]any{"ename": "ValueError", "evalue": "bad", "traceback": []string{"\x1b[31mTrace\x1b[0m", "ValueError: bad"}}},
		{"status", map[string]any{"execution_state": "idle"}},
		{"execute_reply", map[string]any{"status": "error", "ename": "ValueError", "evalue": "bad"}},
	} {
		raw, _ := json.Marshal(f.content)
		msg, _ := json.Marshal(Message{Header: Header{MsgType: f.kind}, ParentHeader: mustJSON(map[string]any{"msg_id": "m"}), Content: raw})
		if err := c.Feed(msg); err != nil {
			t.Fatal(err)
		}
	}
	out := c.Finish("Stopped after 3 s (execution_timeout).")
	if out.OK || out.Stdout != "" || out.Error != "Stopped after 3 s (execution_timeout).\nTrace\nValueError: bad" || len(out.Outputs) != 1 {
		t.Fatalf("outcome: %+v", out)
	}
	if err := NewCollector("x").Feed([]byte("not json")); err == nil {
		t.Fatal("a bad frame must fail")
	}
}

func newClient(t *testing.T, f *fakeJupyter) *Client {
	t.Helper()
	return NewClient(OptionsFrom(f.config()))
}

func TestRESTTokenAndErrors(t *testing.T) {
	f := newFakeJupyter(t, "tok")
	c := newClient(t, f)
	ctx := context.Background()
	text, err := c.Test(ctx)
	if err != nil || !strings.Contains(text, "Connected to Jupyter Server 9.9; kernels: python3; 0 running.") {
		t.Fatalf("Test: %q %v", text, err)
	}
	if raw, err := c.Request(ctx, "GET", "api/contents/missing", nil, nil, true); err != nil || raw != nil {
		t.Fatalf("404 ok: %v %v", raw, err)
	}
	_, err = c.Request(ctx, "GET", "api/contents/missing", nil, nil, false)
	var je *JupyterError
	if !errors.As(err, &je) || !strings.Contains(err.Error(), "GET api/contents/missing: HTTP 404: No such file or directory: missing") {
		t.Fatalf("404: %v", err)
	}
	wrong := NewClient(Options{URL: f.srv.URL, Token: "nope", VerifyTLS: true})
	_, err = wrong.Request(ctx, "GET", "api/status", nil, nil, false)
	if err == nil || !strings.Contains(err.Error(), "refused the request (HTTP 403): check the token or password in the settings.") {
		t.Fatalf("403: %v", err)
	}
	dead := NewClient(Options{URL: "http://127.0.0.1:1", Token: "x", VerifyTLS: true})
	if _, err := dead.Test(ctx); err == nil || !strings.HasPrefix(err.Error(), "Cannot reach JupyterLab at http://127.0.0.1:1: ") {
		t.Fatalf("unreachable: %v", err)
	}
}

func TestPasswordLogin(t *testing.T) {
	f := newFakeJupyter(t, "")
	f.password = "secret"
	ctx := context.Background()
	c := NewClient(Options{URL: f.srv.URL, Password: "secret", VerifyTLS: true})
	if _, err := c.Test(ctx); err != nil {
		t.Fatal(err)
	}
	// POSTs carry the xsrf header the fake demands.
	if err := c.EnsureDir(ctx, "a/b"); err != nil {
		t.Fatal(err)
	}
	bad := NewClient(Options{URL: f.srv.URL, Password: "wrong", VerifyTLS: true})
	_, err := bad.Test(ctx)
	if err == nil || !strings.Contains(err.Error(), "Login to JupyterLab at "+f.srv.URL+" failed: check the password in the settings.") {
		t.Fatalf("wrong password: %v", err)
	}
}

func TestContents(t *testing.T) {
	f := newFakeJupyter(t, "t")
	c, ctx := newClient(t, f), context.Background()
	if err := c.EnsureDir(ctx, "T/c1/sub dir"); err != nil {
		t.Fatal(err)
	}
	data := []byte{0, 1, 2, 255}
	if _, err := c.Upload(ctx, "T/c1/sub dir/a.bin", data); err != nil {
		t.Fatal(err)
	}
	f.put("T/c1/.hidden", "x")
	f.put("T/c1/.ipynb_checkpoints/n-checkpoint.ipynb", "x")
	f.put("T/c1/top.txt", "hi")
	files, err := c.Files(ctx, "T/c1")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 || files["sub dir/a.bin"].Size != 4 || files["top.txt"].Path != "T/c1/top.txt" {
		t.Fatalf("files: %+v", files)
	}
	got, err := c.Download(ctx, "T/c1/sub dir/a.bin")
	if err != nil || string(got) != string(data) {
		t.Fatalf("download: %v %v", got, err)
	}
	if _, err := c.Download(ctx, "T/c1/none"); err == nil || !strings.Contains(err.Error(), "T/c1/none is gone from JupyterLab.") {
		t.Fatalf("gone: %v", err)
	}
	if err := c.WriteNotebook(ctx, "T/c1/n.ipynb", map[string]any{"cells": []any{}, "nbformat": 4}); err != nil {
		t.Fatal(err)
	}
	if raw, err := c.ReadNotebook(ctx, "T/c1/n.ipynb"); err != nil || !strings.Contains(string(raw), `"nbformat":4`) {
		t.Fatalf("notebook: %s %v", raw, err)
	}
}

func TestSessionAndKernel(t *testing.T) {
	f := newFakeJupyter(t, "t")
	c, ctx := newClient(t, f), context.Background()
	k1, err := c.Session(ctx, "T/c/analysis.ipynb")
	if err != nil {
		t.Fatal(err)
	}
	if k2, _ := c.Session(ctx, "T/c/analysis.ipynb"); k2 != k1 {
		t.Fatalf("same notebook, other kernel: %s %s", k1, k2)
	}
	if state, ok, err := c.KernelState(ctx, k1); err != nil || !ok || state != "idle" {
		t.Fatalf("state: %s %v %v", state, ok, err)
	}
	if err := c.CloseSession(ctx, "T/c/analysis.ipynb"); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := c.KernelState(ctx, k1); ok {
		t.Fatal("kernel still there")
	}
	if err := c.Shutdown(ctx, "gone"); err != nil {
		t.Fatalf("shutdown of a missing kernel: %v", err)
	}
}

func TestExecute(t *testing.T) {
	f := newFakeJupyter(t, "t")
	f.OnRun = func(k *fakeKernel, code string) kernelReply {
		switch code {
		case "ok":
			return kernelReply{Stream: "printed\n", Result: "42", PNG: "iVBOR"}
		case "bad":
			return kernelReply{Err: "ZeroDivisionError: division by zero"}
		case "hang":
			return kernelReply{Hang: true}
		case "stuck":
			return kernelReply{Stuck: true}
		}
		return kernelReply{}
	}
	c, ctx := newClient(t, f), context.Background()
	kernel, _ := c.Session(ctx, "T/a.ipynb")
	out, err := c.Execute(ctx, kernel, "ok", ExecuteOptions{})
	if err != nil || !out.OK || out.Stdout != "printed\n" || out.Result != "42" || len(out.Images) != 1 {
		t.Fatalf("ok: %+v %v", out, err)
	}
	out, _ = c.Execute(ctx, kernel, "bad", ExecuteOptions{})
	if out.OK || out.Error != "Traceback\nZeroDivisionError: division by zero" || out.ErrName != "ZeroDivisionError" {
		t.Fatalf("bad: %+v", out)
	}
	// Timeout: interrupt, the kernel comes back with KeyboardInterrupt.
	start := time.Now()
	out, _ = c.Execute(ctx, kernel, "hang", ExecuteOptions{Timeout: 300 * time.Millisecond})
	if out.OK || out.Unresponsive || !strings.HasPrefix(out.Error, "Stopped after 0 s (execution_timeout).\n") || !strings.Contains(out.Error, "KeyboardInterrupt") || time.Since(start) > 5*time.Second {
		t.Fatalf("hang: %+v", out)
	}
	// Cancel through the context.
	cctx, cancel := context.WithCancel(ctx)
	go func() { time.Sleep(200 * time.Millisecond); cancel() }()
	out, _ = c.Execute(cctx, kernel, "hang", ExecuteOptions{Timeout: time.Minute})
	if out.OK || out.Interrupted != "Cancelled by the user." || !strings.HasPrefix(out.Error, "Cancelled by the user.\n") {
		t.Fatalf("cancel: %+v", out)
	}
	// A kernel that ignores the interrupt.
	out, _ = c.Execute(ctx, kernel, "stuck", ExecuteOptions{Timeout: 200 * time.Millisecond, Grace: 300 * time.Millisecond})
	if out.OK || !out.Unresponsive || !strings.HasPrefix(out.Error, "Stopped after 0 s") {
		t.Fatalf("stuck: %+v", out)
	}
	if !f.wasRequested("POST /api/kernels/" + kernel + "/interrupt") {
		t.Fatal("no interrupt sent")
	}
}

func TestExecuteSilentOptions(t *testing.T) {
	got := executeContent("x", ExecuteOptions{Silent: true, UserExpressions: map[string]string{"a": "b"}})
	if got["silent"] != true || got["store_history"] != false || got["user_expressions"].(map[string]string)["a"] != "b" {
		t.Fatalf("%v", got)
	}
	if got := executeContent("x", ExecuteOptions{}); got["store_history"] != true || got["silent"] != false {
		t.Fatalf("%v", got)
	}
	if got := executeContent("x", ExecuteOptions{NoHistory: true}); got["store_history"] != false {
		t.Fatalf("%v", got)
	}
}

func TestAnswersAndStart(t *testing.T) {
	f := newFakeJupyter(t, "t")
	f.OnRun = func(k *fakeKernel, code string) kernelReply {
		return kernelReply{Hang: strings.Contains(code, "sleep")}
	}
	c, ctx := newClient(t, f), context.Background()
	kernel, _ := c.Session(ctx, "T/a.ipynb")
	if ok, err := c.Answers(ctx, kernel, 2*time.Second); err != nil || !ok {
		t.Fatalf("answers: %v %v", ok, err)
	}
	f.kernel(kernel).Answers = false
	if ok, _ := c.Answers(ctx, kernel, 300*time.Millisecond); ok {
		t.Fatal("a busy kernel must not answer")
	}
	if err := c.Start(ctx, kernel, "sleep"); err != nil { // returns once busy
		t.Fatal(err)
	}
	if err := c.Interrupt(ctx, kernel); err != nil {
		t.Fatal(err)
	}
	if err := c.Start(ctx, "nope", "x"); err == nil || !strings.Contains(err.Error(), "Cannot connect to the kernel at ") {
		t.Fatalf("start on a missing kernel: %v", err)
	}
}

// --- the exchange folder ------------------------------------------------------------

// fakeRemote is the Client's contents API in memory (the python FakeClient).
type fakeRemote struct {
	files    map[string][]byte
	uploaded []string
}

func (r *fakeRemote) Files(ctx context.Context, folder string) (map[string]Model, error) {
	out := map[string]Model{}
	for name, data := range r.files {
		out[name] = Model{LastModified: "t", Size: int64(len(data))}
	}
	return out, nil
}
func (r *fakeRemote) Download(ctx context.Context, p string) ([]byte, error) {
	return r.files[strings.SplitN(p, "/", 3)[2]], nil
}
func (r *fakeRemote) Upload(ctx context.Context, p string, data []byte) (Model, error) {
	r.uploaded = append(r.uploaded, p)
	return Model{LastModified: "t"}, nil
}
func (r *fakeRemote) EnsureDir(ctx context.Context, p string) error { return nil }

func offlineBridge(t *testing.T, files map[string][]byte) (*Bridge, string, *fakeRemote) {
	t.Helper()
	tmp := t.TempDir()
	b := NewBridge(config.Config{JupyterURL: "http://jupyter.test", JupyterFolder: "ChemAssistent"}, "conv", filepath.Join(tmp, "exchange"))
	if err := os.MkdirAll(b.LocalDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	remote := &fakeRemote{files: files}
	if files == nil {
		remote.files = map[string][]byte{}
	}
	b.contents = remote
	return b, tmp, remote
}

func TestSyncDownNeverWritesOutsideTheExchangeFolder(t *testing.T) {
	b, tmp, _ := offlineBridge(t, map[string][]byte{"../escaped.txt": []byte("x"), "ok.txt": []byte("fine"),
		"jobs/j.json": []byte("{}"), Notebook: []byte("{}"), "/abs.txt": []byte("x")})
	res, err := b.SyncDown(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(res.Files, ",") != "ok.txt" {
		t.Fatalf("files: %v", res.Files)
	}
	if _, err := os.Stat(filepath.Join(tmp, "escaped.txt")); err == nil {
		t.Fatal("wrote outside the folder")
	}
	joined := strings.Join(res.Notes, "\n")
	if !strings.Contains(joined, "../escaped.txt was not copied from JupyterLab: its path leaves the exchange folder.") ||
		!strings.Contains(joined, "/abs.txt was not copied") || len(res.Notes) != 2 {
		t.Fatalf("notes: %v", res.Notes)
	}
}

func TestSyncDownThroughASymlinkedFolder(t *testing.T) {
	b, tmp, _ := offlineBridge(t, map[string][]byte{"link/x.txt": []byte("x")})
	outside := filepath.Join(tmp, "outside")
	if err := os.Mkdir(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(b.LocalDir(), "link")); err != nil {
		t.Skip("no symlinks here")
	}
	res, _ := b.SyncDown(context.Background())
	if len(res.Files) != 0 || len(res.Notes) != 1 {
		t.Fatalf("%+v", res)
	}
	if _, err := os.Stat(filepath.Join(outside, "x.txt")); err == nil {
		t.Fatal("wrote through the symlink")
	}
}

func TestSyncUpSkipsSymlinksAndDotfiles(t *testing.T) {
	b, tmp, remote := offlineBridge(t, nil)
	secret := filepath.Join(tmp, "secret.txt")
	_ = os.WriteFile(secret, []byte("private"), 0o600)
	_ = os.WriteFile(filepath.Join(b.LocalDir(), "data.csv"), []byte("a,b\n"), 0o644)
	_ = os.WriteFile(filepath.Join(b.LocalDir(), ".hidden"), []byte("x"), 0o644)
	_ = os.MkdirAll(filepath.Join(b.LocalDir(), ".dot", "in"), 0o755)
	_ = os.WriteFile(filepath.Join(b.LocalDir(), ".dot", "in", "f"), []byte("x"), 0o644)
	_ = os.MkdirAll(filepath.Join(b.LocalDir(), "sub"), 0o755)
	_ = os.WriteFile(filepath.Join(b.LocalDir(), "sub", "n.txt"), []byte("n"), 0o644)
	if err := os.Symlink(secret, filepath.Join(b.LocalDir(), "link.txt")); err != nil {
		t.Skip("no symlinks here")
	}
	res, err := b.SyncUp(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(res.Files, ",") != "data.csv,sub/n.txt" || strings.Join(remote.uploaded, ",") != "ChemAssistent/conv/data.csv,ChemAssistent/conv/sub/n.txt" {
		t.Fatalf("up: %+v %v", res, remote.uploaded)
	}
	// Nothing is sent again.
	remote.uploaded = nil
	if res, _ := b.SyncUp(context.Background()); len(res.Files) != 0 || len(remote.uploaded) != 0 {
		t.Fatalf("again: %+v", res)
	}
}

func TestAFileTooLargeIsNotedOnEverySync(t *testing.T) {
	old := MaxTransferBytes
	MaxTransferBytes = 3
	t.Cleanup(func() { MaxTransferBytes = old })
	b, _, _ := offlineBridge(t, map[string][]byte{"big.bin": []byte("0123456789"), "ok.txt": []byte("ok")})
	for i := 0; i < 2; i++ {
		res, _ := b.SyncDown(context.Background())
		found := false
		for _, n := range res.Notes {
			found = found || (strings.HasPrefix(n, "big.bin was not copied from JupyterLab: larger than ") && strings.HasSuffix(n, " MB."))
		}
		if !found {
			t.Fatalf("round %d: %v", i, res.Notes)
		}
	}
	if _, err := os.Stat(filepath.Join(b.LocalDir(), "big.bin")); err == nil {
		t.Fatal("copied")
	}
	// A big local file: noted once, then recorded.
	_ = os.WriteFile(filepath.Join(b.LocalDir(), "huge.bin"), []byte("0123456789"), 0o644)
	if res, _ := b.SyncUp(context.Background()); len(res.Notes) != 1 || !strings.HasPrefix(res.Notes[0], "huge.bin was not sent to JupyterLab: larger than ") {
		t.Fatalf("%+v", res)
	}
}

func TestManifestIsPythonCompatible(t *testing.T) {
	b, _, _ := offlineBridge(t, nil)
	path := filepath.Join(b.LocalDir(), "a.txt")
	_ = os.WriteFile(path, []byte("abc"), 0o644)
	info, _ := os.Stat(path)
	// As jupyter.py writes it (plus a key this code does not know).
	py := `{"local": {"a.txt": [3, ` + itoa(info.ModTime().UnixNano()) + `]}, "remote": {"b.txt": "2026-01-01T00:00:00Z", "n": null}, "future": 1}`
	_ = os.WriteFile(filepath.Join(b.LocalDir(), SyncFile), []byte(py), 0o600)
	res, _ := b.SyncUp(context.Background())
	if len(res.Files) != 0 {
		t.Fatalf("a.txt is recorded: %v", res.Files)
	}
	if err := b.MarkLocal([]string{path}); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(filepath.Join(b.LocalDir(), SyncFile))
	var back map[string]json.RawMessage
	if err := json.Unmarshal(raw, &back); err != nil || string(back["future"]) != "1" || back["local"] == nil || back["remote"] == nil {
		t.Fatalf("%s %v", raw, err)
	}
	if st, _ := os.Stat(filepath.Join(b.LocalDir(), SyncFile)); st.Mode().Perm() != 0o600 && os.PathSeparator == '/' {
		t.Fatalf("mode %v", st.Mode())
	}
}

func itoa(n int64) string { b, _ := json.Marshal(n); return string(b) }

// --- Run, jobs and the provider against the fake server ---------------------------------

func newBridge(t *testing.T, f *fakeJupyter, id string) *Bridge {
	t.Helper()
	return NewBridge(f.config(), id, filepath.Join(t.TempDir(), "exchange", id))
}

func TestRunRecordsTheCellAndSyncsBothWays(t *testing.T) {
	f := newFakeJupyter(t, "t")
	b := newBridge(t, f, "c1")
	f.OnRun = func(k *fakeKernel, code string) kernelReply {
		if strings.HasPrefix(code, "n = ") {
			f.put("T/c1/double.txt", "42") // what the code wrote in the kernel's folder
			return kernelReply{Result: "21", Stream: "hi\n"}
		}
		return kernelReply{Result: "22"}
	}
	_ = os.MkdirAll(b.LocalDir(), 0o755)
	_ = os.WriteFile(filepath.Join(b.LocalDir(), "input.txt"), []byte("21"), 0o644)
	out, err := b.Run(context.Background(), "n = 21", "double it", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if !out.OK || out.Result != "21" || strings.Join(out.Uploaded, ",") != "input.txt" || strings.Join(out.Downloaded, ",") != "double.txt" || out.NewKernel {
		t.Fatalf("%+v", out)
	}
	if data, _ := os.ReadFile(filepath.Join(b.LocalDir(), "double.txt")); string(data) != "42" {
		t.Fatalf("double.txt: %q", data)
	}
	if v, _ := f.get("T/c1/input.txt"); v != "21" {
		t.Fatal("input.txt not uploaded")
	}
	raw, _ := b.Client.ReadNotebook(context.Background(), b.Notebook())
	var nb struct {
		Cells []struct {
			Source   string
			Metadata map[string]map[string]string
			Outputs  []map[string]any
		}
	}
	if err := json.Unmarshal(raw, &nb); err != nil || len(nb.Cells) != 3 {
		t.Fatalf("notebook: %s %v", raw, err)
	}
	last := nb.Cells[2]
	if last.Source != "n = 21" || last.Metadata["chemassistent"]["purpose"] != "double it" || len(last.Outputs) != 2 {
		t.Fatalf("cell: %+v", last)
	}
	// Variables persist; nothing is sent again; same kernel.
	again, err := b.Run(context.Background(), "n + 1", "", time.Minute)
	if err != nil || again.Result != "22" || len(again.Uploaded) != 0 || again.NewKernel || again.Kernel != out.Kernel {
		t.Fatalf("again: %+v %v", again, err)
	}
	// The preamble ran silently, without history.
	if k := f.kernel(out.Kernel); k.Runs[0] != Preamble {
		t.Fatalf("runs: %v", k.Runs)
	}
}

func TestRunNewKernelAfterEarlierRuns(t *testing.T) {
	f := newFakeJupyter(t, "t")
	b := newBridge(t, f, "c2")
	f.OnRun = func(k *fakeKernel, code string) kernelReply { return kernelReply{} }
	if _, err := b.Run(context.Background(), "1", "", time.Minute); err != nil {
		t.Fatal(err)
	}
	// The kernel is shut down; another process (a resumed conversation) runs again.
	_ = b.Client.CloseSession(context.Background(), b.Notebook())
	resumed := NewBridge(f.config(), "c2", b.LocalDir())
	out, err := resumed.Run(context.Background(), "2", "", time.Minute)
	if err != nil || !out.NewKernel {
		t.Fatalf("%+v %v", out, err)
	}
}

func TestRunCancelInterruptsAndStillSyncs(t *testing.T) {
	f := newFakeJupyter(t, "t")
	b := newBridge(t, f, "c3")
	f.OnRun = func(k *fakeKernel, code string) kernelReply { return kernelReply{Hang: true} }
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(300 * time.Millisecond); cancel() }()
	out, err := b.Run(ctx, "while True: pass", "spin", time.Minute)
	if err != nil || out.OK || out.Interrupted != "Cancelled by the user." {
		t.Fatalf("%+v %v", out, err)
	}
	raw, _ := b.Client.ReadNotebook(context.Background(), b.Notebook())
	if !strings.Contains(string(raw), "while True: pass") {
		t.Fatal("the cell was not recorded")
	}
}

func TestStartJobAndStatus(t *testing.T) {
	f := newFakeJupyter(t, "t")
	b := newBridge(t, f, "c4")
	oldProbe, oldWait := JobProbe, ProbeTimeout
	JobProbe, ProbeTimeout = time.Hour, 300*time.Millisecond
	t.Cleanup(func() { JobProbe, ProbeTimeout = oldProbe, oldWait })
	f.OnRun = func(k *fakeKernel, code string) kernelReply { return kernelReply{Hang: true} }
	started, err := b.StartJob("job-abc123", "import time\ntime.sleep(5)", "nap")
	if err != nil {
		t.Fatal(err)
	}
	if started.Kernel == "" || started.NotebookURL != f.srv.URL+"/lab/tree/T/c4/jobs/job-abc123.ipynb" {
		t.Fatalf("%+v", started)
	}
	nb, _ := f.get("T/c4/jobs/job-abc123.ipynb")
	if !strings.Contains(nb, "# Background job job-abc123") || !strings.Contains(nb, "import time\\ntime.sleep(5)") {
		t.Fatalf("job notebook: %s", nb)
	}
	k := f.kernel(started.Kernel)
	if len(k.Runs) != 1 || !strings.HasSuffix(k.Runs[0], "\n_ca_job('import time\\ntime.sleep(5)', 'job-abc123', 20000)\n") || !strings.HasPrefix(k.Runs[0], "def _ca_job(") {
		t.Fatalf("what the kernel got: %.200q", k.Runs)
	}
	// Kernel "busy" and the state file says running: running; after the probe interval a kernel
	// that answers is lost.
	f.mu.Lock()
	k.State = "busy"
	k.Answers = false
	f.mu.Unlock()
	st, err := b.JobStatus("job-abc123", started.Kernel)
	if err != nil || st.State != "running" {
		t.Fatalf("running: %+v %v", st, err)
	}
	f.mu.Lock()
	k.Answers = true
	f.mu.Unlock()
	if st, _ := b.JobStatus("job-abc123", started.Kernel); st.State != "running" { // probed a moment ago
		t.Fatalf("probe is rate limited: %+v", st)
	}
	JobProbe = 0
	st, _ = b.JobStatus("job-abc123", started.Kernel)
	if st.State != "lost" || !strings.Contains(st.Error, "The job's kernel was restarted (now idle): it ran out of memory or crashed") {
		t.Fatalf("lost: %+v", st)
	}
	// The state file wins over everything.
	f.put("T/c4/jobs/job-abc123.json", `{"state": "done", "result": "49", "output": "squaring 7\n", "output_chars": 11, "figures": ["x.png"], "finished": 5.5}`)
	st, _ = b.JobStatus("job-abc123", started.Kernel)
	if st.State != "done" || st.Result != "49" || st.Figures[0] != "x.png" || st.OutputChars != 11 || st.Finished != 5.5 {
		t.Fatalf("done: %+v", st)
	}
	// A kernel that is gone.
	f.put("T/c4/jobs/job-abc123.json", `{"state": "running"`) // being written
	if err := b.CancelJob("job-abc123"); err != nil {
		t.Fatal(err)
	}
	st, _ = b.JobStatus("job-abc123", started.Kernel)
	if st.State != "lost" || !strings.Contains(st.Error, "The job's kernel is gone: ") {
		t.Fatalf("gone: %+v", st)
	}
	f.put("T/c4/jobs/job-abc123.log", "line1\nline2\nline3\n")
	if tail, err := b.JobLog("job-abc123", 8); err != nil || tail != "2\nline3\n" {
		t.Fatalf("tail: %q %v", tail, err)
	}
	if tail, _ := b.JobLog("job-abc123", 100); tail != "line1\nline2\nline3\n" {
		t.Fatalf("tail: %q", tail)
	}
	if tail, _ := b.JobLog("job-none", 100); tail != "" {
		t.Fatalf("missing log: %q", tail)
	}
}

func TestAJobThatDidNotStartLeavesNoKernel(t *testing.T) {
	f := newFakeJupyter(t, "t")
	b := newBridge(t, f, "c5")
	f.noChannels = true // the websocket is refused
	if _, err := b.StartJob("job-x", "1", "one"); err == nil || !strings.Contains(err.Error(), "Cannot connect to the kernel at ") {
		t.Fatalf("%v", err)
	}
	for _, p := range f.sessionPaths() {
		if strings.Contains(p, "/jobs/") {
			t.Fatalf("a session is left: %s", p)
		}
	}
	f.mu.Lock()
	n := len(f.kernels)
	f.mu.Unlock()
	if n != 0 {
		t.Fatalf("%d kernels left", n)
	}
}

func TestFinishJobBusyAndDownload(t *testing.T) {
	f := newFakeJupyter(t, "t")
	b := newBridge(t, f, "c7")
	f.OnRun = func(k *fakeKernel, code string) kernelReply { return kernelReply{Hang: true} }
	started, err := b.StartJob("job-1", "1", "one")
	if err != nil {
		t.Fatal(err)
	}
	f.put("T/c7/result.csv", "1,2")
	b.Lock.Lock()
	// FinishJob closes the session, then waits 5 s for the lock; give it less by holding the lock.
	done := make(chan error, 1)
	go func() { _, err := b.FinishJob("job-1"); done <- err }()
	select {
	case err := <-done:
		t.Fatalf("finished while the folder was busy: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	b.Lock.Unlock()
	if err := <-done; err != nil {
		t.Fatalf("FinishJob: %v", err)
	}
	if f.kernel(started.Kernel) != nil {
		t.Fatal("the job's kernel still runs")
	}
	if data, _ := os.ReadFile(filepath.Join(b.LocalDir(), "result.csv")); string(data) != "1,2" {
		t.Fatalf("result.csv: %q", data)
	}
	if _, err := os.Stat(filepath.Join(b.LocalDir(), JobsFolder)); err == nil {
		t.Fatal("jobs/ was synced")
	}
}

func TestFinishJobErrBusy(t *testing.T) {
	f := newFakeJupyter(t, "t")
	b := newBridge(t, f, "c8")
	oldWait := FinishWait
	FinishWait = 300 * time.Millisecond
	t.Cleanup(func() { FinishWait = oldWait })
	b.Lock.Lock()
	defer b.Lock.Unlock()
	start := time.Now()
	_, err := b.FinishJob("job-none")
	if !errors.Is(err, jobs.ErrBusy) || time.Since(start) < 250*time.Millisecond {
		t.Fatalf("%v after %v", err, time.Since(start))
	}
}

func TestProvider(t *testing.T) {
	f := newFakeJupyter(t, "t")
	dir := t.TempDir()
	p := NewProvider()
	p.LocalDir = func(c string) string { return filepath.Join(dir, c) }
	cfg := f.config()
	job := jobs.Job{Conversation: "conv", Server: f.srv.URL, Folder: "Old/conv"}
	b1, err := p.Bridge(job, cfg)
	if err != nil {
		t.Fatal(err)
	}
	b2, _ := p.Bridge(job, cfg)
	if b1 != b2 {
		t.Fatal("not cached")
	}
	if got := b1.(*Bridge).Folder(); got != "Old/conv" { // even if jupyter_folder changed since
		t.Fatalf("folder %q", got)
	}
	if _, err := p.Bridge(jobs.Job{Conversation: "conv", Server: "http://other:1", Folder: "x"}, cfg); err == nil ||
		err.Error() != "The job runs on http://other:1, but the settings name another JupyterLab." {
		t.Fatalf("other server: %v", err)
	}
	var je *jobs.JupyterError
	if _, err := p.Bridge(job, config.Config{}); !errors.As(err, &je) || je.Message != "JupyterLab is off in the settings." {
		t.Fatalf("off: %v", err)
	}
	// The watcher's bridge and the window's share the folder's lock.
	if NewBridge(cfg, "conv", filepath.Join(dir, "conv")).Lock != b1.(*Bridge).Lock {
		t.Fatal("no shared lock")
	}
}

func TestFolderLockTryLock(t *testing.T) {
	l := FolderLock(t.TempDir())
	l.Lock()
	if l.TryLock(20 * time.Millisecond) {
		t.Fatal("took a held lock")
	}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); time.Sleep(50 * time.Millisecond); l.Unlock() }()
	if !l.TryLock(2 * time.Second) {
		t.Fatal("did not get the freed lock")
	}
	wg.Wait()
	l.Unlock()
}

func TestNoProcessesAreStarted(t *testing.T) {
	entries, _ := filepath.Glob("*.go")
	for _, e := range entries {
		if strings.HasSuffix(e, "_test.go") {
			continue
		}
		data, _ := os.ReadFile(e)
		if strings.Contains(string(data), `"os/exec"`) {
			t.Errorf("%s imports os/exec: Go never starts Python", e)
		}
	}
}
