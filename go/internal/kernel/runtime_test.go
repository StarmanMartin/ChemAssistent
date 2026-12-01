package kernel

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

const tag = "v402.0.1"

func newRT(k Kernel) *Runtime {
	return New(k, Options{Tag: tag, RestartWait: 40 * time.Millisecond})
}

func request(code string) Request {
	return Request{URL: "http://eln.test", User: "ann", Password: "s3cret-pw", Token: "tok-123", VerifyTLS: true, Code: code}
}

func decodeArg(t *testing.T, cell string) map[string]any {
	t.Helper()
	i := strings.Index(cell, "(\"")
	j := strings.Index(cell[i:], "\")")
	raw, err := base64.StdEncoding.DecodeString(cell[i+2 : i+j])
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestRunSequenceAndResult(t *testing.T) {
	k := goodKernel(func(code string) map[string]any {
		return map[string]any{"ok": true, "stdout": "hi\n", "result": map[string]any{"a": 1}, "error": ""}
	})
	rt := newRT(k)
	res := rt.Run(context.Background(), request("print('hi')"))
	if !res.OK || res.Stdout != "hi\n" || string(res.Result) != `{"a":1}` || res.Error != "" || res.NewKernel {
		t.Fatalf("%+v", res)
	}
	want := []string{"define:provision.py", "_ca_provision", "define:preamble.py", "_ca_setup", "_ca_login", "_ca_run"}
	got := names(k)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("calls %v", got)
	}
	// the run request carries the code and no credentials
	last := k.snapshot()[len(want)-1]
	if m := decodeArg(t, last.Code); m["code"] != "print('hi')" {
		t.Fatalf("%v", m)
	}
	// every call is silent and without history
	for _, c := range k.snapshot() {
		if !c.Opts.Silent || c.Opts.StoreHistory {
			t.Fatalf("not silent: %+v", c.Opts)
		}
	}
	// release folder and tag reach the kernel
	setup := k.snapshot()[3].Code
	if !strings.Contains(setup, `"~/.chemassistent/chemotionapi/v402.0.1"`) {
		t.Fatalf("setup cell: %s", setup)
	}
	prov := k.snapshot()[1].Code
	if !strings.Contains(prov, `"402.0.1"`) || !strings.Contains(prov, "900") {
		t.Fatalf("provision cell: %s", prov)
	}
	// the second run: nothing is defined or set up again, but the credentials go along again
	// (the kernel keeps only a hash and decides itself whether to log in)
	rt.Run(context.Background(), request("result = 2"))
	if got := names(k); len(got) != len(want)+2 || got[len(got)-2] != "_ca_login" || got[len(got)-1] != "_ca_run" {
		t.Fatalf("calls after the second run: %v", got)
	}
}

func TestCredentialsOnlyInTheSilentLogin(t *testing.T) {
	k := goodKernel(nil)
	rt := newRT(k)
	rt.Run(context.Background(), request("result = 1"))
	for _, c := range k.snapshot() {
		sawCred := strings.Contains(c.Code, "s3cret-pw") || strings.Contains(c.Code, "tok-123")
		encoded := strings.Contains(c.Code, base64.StdEncoding.EncodeToString([]byte("s3cret-pw")))
		if sawCred || encoded {
			t.Fatalf("plain credential in a cell: %.80s", c.Code)
		}
		if fn(c.Code) == "_ca_login" {
			m := decodeArg(t, c.Code)
			if m["password"] != "s3cret-pw" || m["token"] != "tok-123" || m["url"] != "http://eln.test" || m["verify_tls"] != true {
				t.Fatalf("login payload %v", m)
			}
			if !c.Opts.Silent || c.Opts.StoreHistory || len(c.Opts.UserExpressions) != 1 || c.Opts.UserExpressions["r"] != "_ca_reply_obj" {
				t.Fatalf("login options %+v", c.Opts)
			}
			if !strings.Contains(c.Code, "except BaseException") {
				t.Fatal("the call is not wrapped: a traceback would show the credential")
			}
		} else if !strings.HasPrefix(fn(c.Code), "define:") && strings.Contains(c.Code, "_ca_login") {
			t.Fatalf("unexpected login mention: %.80s", c.Code)
		}
	}
}

func TestCredentialsGoWithEveryRun(t *testing.T) {
	k := goodKernel(nil)
	rt := newRT(k)
	var sent []map[string]any
	collect := func() {
		sent = nil
		for _, c := range k.snapshot() {
			if fn(c.Code) == "_ca_login" {
				sent = append(sent, decodeArg(t, c.Code))
			}
		}
	}
	rt.Run(context.Background(), request("1"))
	rt.Run(context.Background(), request("2"))
	changed := request("3")
	changed.Password = "other"
	changed.Token = ""
	changed.VerifyTLS = false
	rt.Run(context.Background(), changed)
	collect()
	if len(sent) != 3 {
		t.Fatalf("logins: %d", len(sent))
	}
	if sent[0]["password"] != "s3cret-pw" || sent[1]["password"] != "s3cret-pw" ||
		sent[2]["password"] != "other" || sent[2]["token"] != "" || sent[2]["verify_tls"] != false {
		t.Fatalf("%v", sent)
	}
	// the login always comes right before its snippet, and nothing but the login cell carries credentials
	got := names(k)
	for i, n := range got {
		if n == "_ca_run" && got[i-1] != "_ca_login" {
			t.Fatalf("run without login: %v", got)
		}
	}
	// The kernel keeps the app's HMAC fingerprint, never the credentials nor a plain hash of them;
	// every login payload carries it, and changed credentials change it.
	pre := PySource("preamble.py")
	if !strings.Contains(pre, `payload.get("fingerprint")`) || strings.Contains(pre, "_ca_creds") ||
		strings.Contains(pre, "hashlib") {
		t.Fatal("preamble.py must keep only the app's fingerprint")
	}
	for i, p := range sent {
		if fp, _ := p["fingerprint"].(string); len(fp) != 64 || strings.Contains(fp, "s3cret") {
			t.Fatalf("payload %d: fingerprint %q", i, fp)
		}
	}
	if sent[0]["fingerprint"] != sent[1]["fingerprint"] || sent[1]["fingerprint"] == sent[2]["fingerprint"] {
		t.Fatalf("fingerprints: %v %v %v", sent[0]["fingerprint"], sent[1]["fingerprint"], sent[2]["fingerprint"])
	}
}

func TestLoginFailureTextsAndRetry(t *testing.T) {
	failing := true
	k := goodKernel(nil)
	inner := k.handler
	k.handler = func(f *fakeKernel, code string, opts ExecOptions, ctx context.Context) (Reply, error) {
		if fn(code) == "_ca_login" && failing {
			return jsonReply(map[string]any{"ok": false, "error": "Login to Chemotion failed: check the API token or user and password in the settings."}), nil
		}
		return inner(f, code, opts, ctx)
	}
	rt := newRT(k)
	res := rt.Run(context.Background(), request("x"))
	if res.OK || res.Error != "Login to Chemotion failed: check the API token or user and password in the settings." || res.Stdout != "" {
		t.Fatalf("%+v", res)
	}
	failing = false
	if res := rt.Run(context.Background(), request("x")); !res.OK {
		t.Fatalf("%+v", res)
	}
	if res := rt.Run(context.Background(), Request{Code: "x"}); res.OK || !strings.Contains(res.Error, "not configured") {
		t.Fatalf("%+v", res)
	}
}

func TestSnippetFailureIsAResult(t *testing.T) {
	k := goodKernel(func(string) map[string]any {
		return map[string]any{"ok": false, "stdout": "partial\n", "result": nil, "error": "Traceback...\nZeroDivisionError: division by zero\n"}
	})
	res := newRT(k).Run(context.Background(), request("1/0"))
	if res.OK || res.Stdout != "partial\n" || !strings.Contains(res.Error, "ZeroDivisionError") || string(res.Result) != "null" {
		t.Fatalf("%+v", res)
	}
}

func TestExchangeGoesToTheKernel(t *testing.T) {
	var seen map[string]any
	k := goodKernel(nil)
	inner := k.handler
	k.handler = func(f *fakeKernel, code string, opts ExecOptions, ctx context.Context) (Reply, error) {
		if fn(code) == "_ca_run" {
			seen = decodeArg(t, code)
		}
		return inner(f, code, opts, ctx)
	}
	req := request("result = exchange")
	req.Exchange = "/srv/jup/conv-1"
	newRT(k).Run(context.Background(), req)
	if seen["exchange"] != "/srv/jup/conv-1" {
		t.Fatalf("%v", seen)
	}
}

func TestSetupAndProvisionErrorsAreResults(t *testing.T) {
	k := goodKernel(nil)
	inner := k.handler
	k.handler = func(f *fakeKernel, code string, opts ExecOptions, ctx context.Context) (Reply, error) {
		if fn(code) == "_ca_provision" {
			return jsonReply(map[string]any{"ok": false, "error": "No matching distribution"}), nil
		}
		return inner(f, code, opts, ctx)
	}
	res := newRT(k).Run(context.Background(), request("1"))
	want := "Installing chemotion_api v402.0.1 in JupyterLab failed: No matching distribution"
	if res.OK || res.Error != want {
		t.Fatalf("%+v", res)
	}
	k2 := goodKernel(nil)
	inner2 := k2.handler
	k2.handler = func(f *fakeKernel, code string, opts ExecOptions, ctx context.Context) (Reply, error) {
		if fn(code) == "_ca_setup" {
			return jsonReply(map[string]any{"ok": false, "error": "import chemotion_api failed: ImportError: x"}), nil
		}
		return inner2(f, code, opts, ctx)
	}
	res = newRT(k2).Run(context.Background(), request("1"))
	if res.Error != "import chemotion_api failed: ImportError: x" {
		t.Fatalf("%+v", res)
	}
	bad := New(goodKernel(nil), Options{Tag: "../evil"})
	if _, err := bad.Provision(context.Background()); err == nil {
		t.Fatal("a tag with a path was accepted")
	}
}

func TestDefineFailureAndTransportError(t *testing.T) {
	k := &fakeKernel{handler: func(f *fakeKernel, code string, opts ExecOptions, ctx context.Context) (Reply, error) {
		return Reply{Status: "error", Error: &ExecError{Name: "SyntaxError", Value: "boom"}}, nil
	}}
	res := newRT(k).Run(context.Background(), request("1"))
	if !strings.Contains(res.Error, "defining provision.py in the kernel failed: SyntaxError: boom") {
		t.Fatalf("%+v", res)
	}
	k = &fakeKernel{handler: func(f *fakeKernel, code string, opts ExecOptions, ctx context.Context) (Reply, error) {
		return Reply{}, errors.New("The connection to the kernel broke: eof")
	}}
	res = newRT(k).Run(context.Background(), request("1"))
	if res.Error != "The connection to the kernel broke: eof" {
		t.Fatalf("%+v", res)
	}
}

// blockingKernel: a snippet that runs until released.
func blockingRun(t *testing.T, release func(f *fakeKernel) bool) *fakeKernel {
	k := goodKernel(nil)
	inner := k.handler
	started := make(chan struct{}, 4)
	k.handler = func(f *fakeKernel, code string, opts ExecOptions, ctx context.Context) (Reply, error) {
		if fn(code) != "_ca_run" || decodeArg(t, code)["code"] == "fast" {
			return inner(f, code, opts, ctx)
		}
		started <- struct{}{}
		// "while True: pass": ends with a KeyboardInterrupt answer once interrupted
		for i := 0; i < 2000; i++ {
			select {
			case <-ctx.Done():
				return Reply{}, ctx.Err()
			case <-time.After(time.Millisecond):
			}
			f.mu.Lock()
			n := f.interrupts
			f.mu.Unlock()
			if n > 0 && release(f) {
				return jsonReply(map[string]any{"ok": false, "stdout": "before\n", "result": nil,
					"error": "Traceback (most recent call last):\nKeyboardInterrupt\n"}), nil
			}
		}
		return Reply{}, errors.New("test: never released")
	}
	return k
}

func TestTimeoutInterrupts(t *testing.T) {
	k := blockingRun(t, func(*fakeKernel) bool { return true })
	rt := newRT(k)
	req := request("while True: pass")
	req.Timeout = 20 * time.Millisecond
	res := rt.Run(context.Background(), req)
	if res.OK || res.Error != "Stopped after 0 s (execution_timeout)." || res.Stdout != "before\n" || res.NewKernel {
		t.Fatalf("%+v", res)
	}
	if k.interrupts != 1 || k.restarts != 0 {
		t.Fatalf("interrupts %d restarts %d", k.interrupts, k.restarts)
	}
	// the kernel survives: the next snippet is a login (credentials, the kernel hashes) and a run
	before := len(k.snapshot())
	if res := rt.Run(context.Background(), request("fast")); !res.OK {
		t.Fatalf("%+v", res)
	}
	if names(k)[before] != "_ca_login" || names(k)[before+1] != "_ca_run" || len(k.snapshot()) != before+2 {
		t.Fatalf("%v", names(k))
	}
}

func TestTimeoutTextUsesWholeSeconds(t *testing.T) {
	k := blockingRun(t, func(*fakeKernel) bool { return true })
	req := request("loop")
	req.Timeout = 1100 * time.Millisecond
	res := newRT(k).Run(context.Background(), req)
	if res.Error != "Stopped after 1 s (execution_timeout)." {
		t.Fatalf("%q", res.Error)
	}
}

func TestIgnoredInterruptRestartsAndLogsInAgain(t *testing.T) {
	released := false
	k := blockingRun(t, func(*fakeKernel) bool { return released })
	rt := newRT(k)
	req := request("signal.signal(SIGINT, SIG_IGN)")
	req.Timeout = 20 * time.Millisecond
	res := rt.Run(context.Background(), req)
	if res.OK || !res.NewKernel || k.restarts != 1 || k.interrupts != 1 {
		t.Fatalf("%+v interrupts %d restarts %d", res, k.interrupts, k.restarts)
	}
	want := "Stopped after 0 s (execution_timeout). The kernel did not react to the interrupt within 0 s and was restarted."
	if res.Error != want {
		t.Fatalf("%q", res.Error)
	}
	before := len(k.snapshot())
	if res := rt.Run(context.Background(), request("fast")); !res.OK {
		t.Fatalf("%+v", res)
	}
	got := names(k)[before:]
	if strings.Join(got, ",") != "define:preamble.py,_ca_setup,_ca_login,_ca_run" {
		t.Fatalf("after the restart: %v", got)
	}
}

func TestRestartFailureIsReported(t *testing.T) {
	k := blockingRun(t, func(*fakeKernel) bool { return false })
	k.restartErr = errors.New("kernel did not come back")
	req := request("hang")
	req.Timeout = 10 * time.Millisecond
	res := newRT(k).Run(context.Background(), req)
	if !res.NewKernel || !strings.HasSuffix(res.Error, "\nRestarting the kernel failed: kernel did not come back") {
		t.Fatalf("%q", res.Error)
	}
}

func TestCancelledByTheUser(t *testing.T) {
	k := blockingRun(t, func(*fakeKernel) bool { return true })
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		eventually(time.Second, func() bool { return len(k.snapshot()) >= 6 })
		cancel()
	}()
	res := newRT(k).Run(ctx, request("loop"))
	if res.OK || res.Error != "Cancelled by the user." || k.interrupts != 1 {
		t.Fatalf("%+v interrupts %d", res, k.interrupts)
	}
}

func TestKernelRestartedBehindOurBack(t *testing.T) {
	k := goodKernel(nil)
	inner := k.handler
	lost := false
	k.handler = func(f *fakeKernel, code string, opts ExecOptions, ctx context.Context) (Reply, error) {
		if fn(code) == "_ca_run" && lost {
			lost = false
			return jsonReply(map[string]any{"ok": false, "ename": "NameError", "error": "call failed: NameError"}), nil
		}
		return inner(f, code, opts, ctx)
	}
	rt := newRT(k)
	rt.Run(context.Background(), request("1"))
	lost = true
	res := rt.Run(context.Background(), request("2"))
	if !res.OK || !res.NewKernel {
		t.Fatalf("%+v", res)
	}
	got := names(k)
	tail := strings.Join(got[len(got)-4:], ",")
	if tail != "define:preamble.py,_ca_setup,_ca_login,_ca_run" {
		t.Fatalf("%v", got)
	}
}

func TestKernelThatKeepsForgetting(t *testing.T) {
	k := goodKernel(nil)
	inner := k.handler
	k.handler = func(f *fakeKernel, code string, opts ExecOptions, ctx context.Context) (Reply, error) {
		if fn(code) == "_ca_setup" {
			return jsonReply(map[string]any{"ok": false, "ename": "NameError"}), nil
		}
		return inner(f, code, opts, ctx)
	}
	res := newRT(k).Run(context.Background(), request("1"))
	if res.OK || !strings.Contains(res.Error, "keeps losing") {
		t.Fatalf("%+v", res)
	}
}

func TestPrepareAndProvision(t *testing.T) {
	k := goodKernel(nil)
	rt := newRT(k)
	info, err := rt.Provision(context.Background())
	if err != nil || !info.Cached || info.Python != "3.14.0" {
		t.Fatalf("%+v %v", info, err)
	}
	pi, err := rt.Prepare(context.Background())
	if err != nil || pi.DistVersion != "402.0.1" || !pi.LibMagic {
		t.Fatalf("%+v %v", pi, err)
	}
	for _, name := range names(k) {
		if name == "_ca_login" {
			t.Fatal("Prepare logs in")
		}
	}
	// provisioned already: Prepare did not provision again
	n := 0
	for _, name := range names(k) {
		if name == "_ca_provision" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("provisioned %d times", n)
	}
	if err := rt.Close(context.Background()); err != nil || k.shutdowns != 1 {
		t.Fatal(err, k.shutdowns)
	}
}

func TestReadOnlyAndCodeCheck(t *testing.T) {
	k := goodKernel(nil)
	inner := k.handler
	k.handler = func(f *fakeKernel, code string, opts ExecOptions, ctx context.Context) (Reply, error) {
		switch fn(code) {
		case "_ca_readonly":
			if decodeStr(code) == "sample.save()" {
				return jsonReply(map[string]any{"ok": false, "reason": "it calls save()"}), nil
			}
			return jsonReply(map[string]any{"ok": true, "reason": ""}), nil
		case "_ca_codecheck":
			if decodeStr(code) == "x = (" {
				return jsonReply(map[string]any{"ok": false, "error": "SyntaxError: '(' was never closed (line 1)"}), nil
			}
			return jsonReply(map[string]any{"ok": true, "error": ""}), nil
		}
		return inner(f, code, opts, ctx)
	}
	rt := newRT(k)
	ctx := context.Background()
	if ok, why, err := rt.ReadOnly(ctx, "sample.save()"); ok || why != "it calls save()" || err != nil {
		t.Fatal(ok, why, err)
	}
	if ok, why, err := rt.ReadOnly(ctx, "result = 1"); !ok || why != "" || err != nil {
		t.Fatal(ok, why, err)
	}
	if got := strings.Join(names(k), ","); got != "define:readonly.py,_ca_readonly,_ca_readonly" {
		t.Fatal(got)
	}
	if err := rt.CheckCode(ctx, "x = 1"); err != nil {
		t.Fatal(err)
	}
	var syn *SyntaxError
	if err := rt.CheckCode(ctx, "x = ("); !errors.As(err, &syn) || !strings.Contains(err.Error(), "never closed") {
		t.Fatal(err)
	}
	// the read-only check needs neither provisioning nor login
	for _, name := range names(k) {
		if name == "_ca_provision" || name == "_ca_login" || name == "_ca_setup" {
			t.Fatal(name)
		}
	}
}

func decodeStr(cell string) string {
	i := strings.Index(cell, "(\"")
	j := strings.Index(cell[i:], "\")")
	raw, _ := base64.StdEncoding.DecodeString(cell[i+2 : i+j])
	return string(raw)
}

func TestCheckerImplementsTrainingChecker(t *testing.T) {
	k := goodKernel(nil)
	k.handler = func(f *fakeKernel, code string, opts ExecOptions, ctx context.Context) (Reply, error) {
		if fn(code) == "_ca_codecheck" {
			if decodeStr(code) == "bad" {
				return jsonReply(map[string]any{"ok": false, "error": "SyntaxError: invalid syntax (line 1)"}), nil
			}
			return jsonReply(map[string]any{"ok": true}), nil
		}
		return Reply{Status: "ok"}, nil
	}
	c := &Checker{Runtime: newRT(k)}
	if c.Check("x = 1") != nil || c.Check("bad") == nil || c.Err() != nil {
		t.Fatal("syntax check")
	}
	down := &fakeKernel{handler: func(*fakeKernel, string, ExecOptions, context.Context) (Reply, error) {
		return Reply{}, errors.New("no kernel")
	}}
	c = &Checker{Runtime: newRT(down)}
	if c.Check("x = 1") == nil || c.Err() == nil {
		t.Fatal("transport error not kept")
	}
}

func TestAPIReference(t *testing.T) {
	var payload map[string]string
	k := goodKernel(nil)
	inner := k.handler
	k.handler = func(f *fakeKernel, code string, opts ExecOptions, ctx context.Context) (Reply, error) {
		if fn(code) == "_ca_apiref" {
			i := strings.Index(code, "(\"")
			j := strings.Index(code[i:], "\", \"")
			payload = unpackDocs(t, code[i+2:i+j])
			if !strings.Contains(code, `"v402.0.1")`) {
				t.Fatalf("no tag: %s", code[len(code)-60:])
			}
			return jsonReply(map[string]any{"ok": true, "markdown": "# chemotion_api reference (tag v402.0.1)\n"}), nil
		}
		return inner(f, code, opts, ctx)
	}
	rt := newRT(k)
	md, err := rt.APIReference(context.Background(), map[string]string{"docs/index.rst": "Title\n=====\n", "docs/ünï.rst": "x"})
	if err != nil || md != "# chemotion_api reference (tag v402.0.1)\n" {
		t.Fatal(md, err)
	}
	if payload["docs/index.rst"] != "Title\n=====\n" || payload["docs/ünï.rst"] != "x" {
		t.Fatalf("%v", payload)
	}
	// the docs reach the kernel after setup (the kernel imports chemotion_api first)
	got := strings.Join(names(k), ",")
	if !strings.Contains(got, "_ca_setup,define:apiref.py,_ca_apiref") {
		t.Fatal(got)
	}
}

func TestProvisionFailureTexts(t *testing.T) {
	k := goodKernel(nil)
	k.handler = func(f *fakeKernel, code string, opts ExecOptions, ctx context.Context) (Reply, error) {
		if fn(code) == "_ca_provision" {
			return jsonReply(map[string]any{"ok": false, "error": "pip timed out after 900 s"}), nil
		}
		return Reply{Status: "ok"}, nil
	}
	_, err := newRT(k).Provision(context.Background())
	if err == nil || err.Error() != "Installing chemotion_api v402.0.1 in JupyterLab failed: pip timed out after 900 s" {
		t.Fatal(err)
	}
}
