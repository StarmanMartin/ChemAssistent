package main

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

const testTag = "v402.0.0"

func needJupyter(t *testing.T) *Client {
	t.Helper()
	if os.Getenv("CHEMASSISTENT_JUPYTER") != "1" {
		t.Skip("set CHEMASSISTENT_JUPYTER=1 (scratch JupyterLab on :8899)")
	}
	token, err := jupyterToken()
	if err != nil {
		t.Fatal(err)
	}
	c, err := NewClient(jupyterURL(), token, "", false)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func needELN(t *testing.T) ELN {
	t.Helper()
	if os.Getenv("CHEMASSISTENT_ELN") != "1" {
		t.Skip("set CHEMASSISTENT_ELN=1 (ELN test instance on :3579)")
	}
	eln, err := loadELN()
	if err != nil {
		t.Fatal(err)
	}
	return eln
}

func newRT(t *testing.T, c *Client, name, tag string, eln ELN) *Runtime {
	t.Helper()
	rt := NewRuntime(c, "g0spike/test-"+name, rootDir, tag, name, eln)
	t.Cleanup(rt.Close)
	if err := rt.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	return rt
}

func TestJupyterExecuteBasics(t *testing.T) {
	c := needJupyter(t)
	rt := newRT(t, c, "basics", testTag, ELN{})
	ctx := context.Background()
	res, err := c.Execute(ctx, rt.KernelID(), "print('hi')\n6*7", ExecuteOptions{StoreHistory: true,
		UserExpressions: map[string]string{"x": "1+1"}}, 30*time.Second, 5*time.Second)
	if err != nil || !res.OK || res.Stdout != "hi\n" || res.Result != "42" || string(res.UserExpressions["x"]["text/plain"]) != `"2"` {
		t.Fatalf("%v %+v", err, res)
	}
	res, err = c.Execute(ctx, rt.KernelID(), "1/0", ExecuteOptions{}, 30*time.Second, 5*time.Second)
	if err != nil || res.OK || !strings.Contains(res.Error, "ZeroDivisionError") {
		t.Fatalf("%v %+v", err, res)
	}
	// timeout -> interrupt, the kernel stays usable
	res, err = c.Execute(ctx, rt.KernelID(), "import time\nwhile True: time.sleep(0.01)", ExecuteOptions{}, 2*time.Second, 10*time.Second)
	if err != nil || res.OK || res.Interrupted == "" || res.Unresponsive || !strings.Contains(res.Error, "KeyboardInterrupt") {
		t.Fatalf("%v %+v", err, res)
	}
	res, err = c.Execute(ctx, rt.KernelID(), "'alive'", ExecuteOptions{}, 30*time.Second, 5*time.Second)
	if err != nil || res.Result != "'alive'" {
		t.Fatalf("%v %+v", err, res)
	}
	// restart: state is gone, kernel answers again
	_, _ = c.Execute(ctx, rt.KernelID(), "marker = 1", ExecuteOptions{}, 30*time.Second, 5*time.Second)
	if err := rt.restart(ctx); err != nil {
		t.Fatal(err)
	}
	res, _ = c.Execute(ctx, rt.KernelID(), "'marker' in globals()", ExecuteOptions{}, 30*time.Second, 5*time.Second)
	if res.Result != "False" {
		t.Fatalf("restart kept state: %+v", res)
	}
}

func TestReadOnlyTableInKernel(t *testing.T) {
	c := needJupyter(t)
	rt := newRT(t, c, "readonly", testTag, ELN{})
	for _, tc := range loadROTable(t) {
		ok, why, err := rt.ReadOnly(context.Background(), tc.Code)
		if err != nil {
			t.Fatal(err)
		}
		if ok != tc.OK || (!tc.OK && why != tc.Reason) {
			t.Errorf("%q: got (%v, %q), want (%v, %q)", tc.Code, ok, why, tc.OK, tc.Reason)
		}
	}
}

func TestProvisionAndMagicShim(t *testing.T) {
	c := needJupyter(t)
	rt := newRT(t, c, "shim", testTag, ELN{})
	ctx := context.Background()
	if _, err := rt.Provision(ctx); err != nil {
		t.Fatal(err)
	}
	// simulate a server without libmagic: the import fails, the shim takes over
	if res, err := c.Execute(ctx, rt.KernelID(), "import sys\nsys.modules['magic'] = None", ExecuteOptions{Silent: true}, 30*time.Second, 5*time.Second); err != nil || !res.OK {
		t.Fatalf("%v %+v", err, res)
	}
	if err := rt.Prepare(ctx); err != nil {
		t.Fatal(err)
	}
	if rt.Info["libmagic"] != false || rt.Info["dist_version"] != PipVersion(testTag) {
		t.Fatalf("%v", rt.Info)
	}
	res, _ := c.Execute(ctx, rt.KernelID(), "import magic; magic.Magic(mime=True).from_file('a.png')", ExecuteOptions{}, 30*time.Second, 5*time.Second)
	if res.Result != "'image/png'" {
		t.Fatalf("%+v", res)
	}
}

func TestELNReadAndSecrecy(t *testing.T) {
	c := needJupyter(t)
	eln := needELN(t)
	rt := newRT(t, c, "eln", testTag, eln)
	ctx := context.Background()

	// An eavesdropper on the same kernel sees every iopub message (as JupyterLab would).
	listener, err := c.dialKernel(ctx, rt.KernelID(), "eavesdropper")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.CloseNow()
	lctx, stop := context.WithCancel(ctx)
	defer stop()
	frames := pump(lctx, listener)

	if _, err := rt.Provision(ctx); err != nil {
		t.Fatal(err)
	}
	if err := rt.Prepare(ctx); err != nil {
		t.Fatal(err)
	}
	r, err := rt.Run(ctx, "print('x')\nresult = [c.label for c in instance.get_root_collection().children]", time.Minute)
	if err != nil || !r.OK || r.Stdout != "x\n" || len(r.Result) < 3 {
		t.Fatalf("%v %+v", err, r)
	}
	// a failing snippet: traceback starts in the snippet, no credentials in it
	r, _ = rt.Run(ctx, "raise ValueError('boom')", time.Minute)
	if r.OK || !strings.Contains(r.Error, "ValueError: boom") || strings.Contains(r.Error, "chemotion_runner") {
		t.Fatalf("%+v", r)
	}
	// nothing sensitive may have crossed the iopub channel or sit in the kernel's history
	secrets := []string{eln.payload()}
	if eln.Password != "" {
		secrets = append(secrets, eln.Password)
	}
	if eln.Token != "" {
		secrets = append(secrets, eln.Token)
	}
	time.Sleep(300 * time.Millisecond)
drain:
	for {
		select {
		case f := <-frames:
			for _, s := range secrets {
				if strings.Contains(string(f.data), s) {
					t.Fatal("a credential showed up on the iopub channel")
				}
			}
		default:
			break drain
		}
	}
	res, err := c.Execute(ctx, rt.KernelID(), "import base64\n_p = "+pyStr(eln.payload())+"\nresult_hist = sum(_p in h for h in _ih)\n_p = None\nresult_hist", ExecuteOptions{Silent: true, UserExpressions: map[string]string{"n": "result_hist"}}, 30*time.Second, 5*time.Second)
	if err != nil || !res.OK {
		t.Fatalf("%v %+v", err, res)
	}
	if string(res.UserExpressions["n"]["text/plain"]) != `"0"` {
		t.Fatalf("a credential is in the kernel's input history: %s", res.UserExpressions["n"]["text/plain"])
	}
}

func TestTimeoutRestartAndRelogin(t *testing.T) {
	c := needJupyter(t)
	eln := needELN(t)
	rt := newRT(t, c, "timeout", testTag, eln)
	ctx := context.Background()
	if _, err := rt.Provision(ctx); err != nil {
		t.Fatal(err)
	}
	r, err := rt.Run(ctx, "while True:\n    pass", 2*time.Second)
	if err != nil || r.OK || r.Restarted || !strings.Contains(r.Error, "KeyboardInterrupt") {
		t.Fatalf("%v %+v", err, r)
	}
	r, err = rt.Run(ctx, "result = 1 + 1", time.Minute)
	if err != nil || !r.OK || string(r.Result) != "2" {
		t.Fatalf("login must survive an interrupt: %v %+v", err, r)
	}
	r, err = rt.Run(ctx, "import signal, time\nsignal.signal(signal.SIGINT, signal.SIG_IGN)\ntime.sleep(600)", 2*time.Second)
	if err != nil || r.OK || !r.Restarted {
		t.Fatalf("expected a restart: %v %+v", err, r)
	}
	r, err = rt.Run(ctx, "result = len(instance.get_root_collection().children) > 0", time.Minute)
	if err != nil || !r.OK || string(r.Result) != "true" {
		t.Fatalf("re-login after restart: %v %+v", err, r)
	}
}

func TestAPIReference(t *testing.T) {
	c := needJupyter(t)
	rt := newRT(t, c, "apiref", testTag, ELN{})
	if _, err := rt.Provision(context.Background()); err != nil {
		t.Fatal(err)
	}
	md, err := rt.APIReference(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(md, "# chemotion_api reference (tag "+testTag+")") || !strings.Contains(md, "class `chemotion_api.") || strings.Contains(md, "could not document") {
		t.Fatalf("reference looks wrong (%d bytes)", len(md))
	}
}

// Password login needs a server with a password and no token; give its URL and password in
// CHEMASSISTENT_JUPYTER_PW_URL / CHEMASSISTENT_JUPYTER_PW (a second scratch server).
func TestJupyterPasswordLogin(t *testing.T) {
	url, pw := os.Getenv("CHEMASSISTENT_JUPYTER_PW_URL"), os.Getenv("CHEMASSISTENT_JUPYTER_PW")
	if url == "" || pw == "" {
		t.Skip("no password server given")
	}
	wrong, _ := NewClient(url, "", "wrong", false)
	if _, err := wrong.Test(context.Background()); err == nil {
		t.Fatal("a wrong password must fail")
	}
	c, err := NewClient(url, "", pw, false)
	if err != nil {
		t.Fatal(err)
	}
	rt := NewRuntime(c, "g0spike/pw", rootDir, testTag, "pw", ELN{})
	t.Cleanup(rt.Close)
	if err := rt.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	res, err := c.Execute(context.Background(), rt.KernelID(), "21*2", ExecuteOptions{}, 30*time.Second, 5*time.Second)
	if err != nil || res.Result != "42" {
		t.Fatalf("%v %+v", err, res)
	}
	if err := c.Upload(context.Background(), "g0spike/pw/a.bin", []byte{0, 1, 2, 255}); err != nil {
		t.Fatal(err)
	}
	b, err := c.Download(context.Background(), "g0spike/pw/a.bin")
	if err != nil || len(b) != 4 || b[3] != 255 {
		t.Fatalf("%v %v", err, b)
	}
	_ = c.Delete(context.Background(), "g0spike/pw/a.bin")
}
