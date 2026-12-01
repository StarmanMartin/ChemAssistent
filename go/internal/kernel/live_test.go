package kernel

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
	"github.com/StarmanMartin/ChemAssistent/go/internal/jupyter"
)

// Live tests against a Jupyter server (CHEMASSISTENT_JUPYTER=1, CHEMASSISTENT_JUPYTER_URL,
// CHEMASSISTENT_JUPYTER_TOKEN_FILE) and, for the ones that log in, the ELN (CHEMASSISTENT_ELN=1,
// CHEMASSISTENT_ELN_CONFIG = a JSON file with ELN_URL, ELN_USER, ELN_PASS; default the chemotionapi
// test config). Secrets are read in code and never printed. Every kernel and session is shut down.

const liveTag = "v402.0.1"

// adapter makes a jupyter.Client satisfy Kernel for one kernel id.
type adapter struct {
	c      *jupyter.Client
	kernel string
}

func (a *adapter) Execute(ctx context.Context, code string, opts ExecOptions) (Reply, error) {
	o, err := a.c.Execute(ctx, a.kernel, code, jupyter.ExecuteOptions{
		Silent: opts.Silent, NoHistory: !opts.StoreHistory, UserExpressions: opts.UserExpressions})
	if err != nil {
		return Reply{}, err
	}
	rep := Reply{Status: "ok", Outputs: o.Outputs, ExecutionCount: o.ExecutionCount,
		UserExpressions: map[string]Expression{}}
	for name, ue := range o.UserExpressions {
		rep.UserExpressions[name] = Expression{Status: ue.Status, Data: ue.Data, ErrName: ue.EName, ErrValue: ue.EValue}
	}
	if !o.OK {
		rep.Status = "error"
		rep.Error = &ExecError{Name: o.ErrName, Value: o.ErrValue, Traceback: o.Error}
	}
	return rep, nil
}
func (a *adapter) Interrupt(ctx context.Context) error { return a.c.Interrupt(ctx, a.kernel) }
func (a *adapter) Restart(ctx context.Context) error   { return a.c.Restart(ctx, a.kernel) }
func (a *adapter) Shutdown(ctx context.Context) error  { return a.c.Shutdown(ctx, a.kernel) }

type liveEnv struct {
	t      *testing.T
	client *jupyter.Client
	k      *adapter
	rt     *Runtime
	root   string
}

func liveJupyter(t *testing.T) *liveEnv {
	t.Helper()
	if os.Getenv("CHEMASSISTENT_JUPYTER") != "1" {
		t.Skip("set CHEMASSISTENT_JUPYTER=1 (+ _URL, _TOKEN_FILE) for the live tests")
	}
	url, file := os.Getenv("CHEMASSISTENT_JUPYTER_URL"), os.Getenv("CHEMASSISTENT_JUPYTER_TOKEN_FILE")
	if url == "" || file == "" {
		t.Skip("CHEMASSISTENT_JUPYTER_URL and CHEMASSISTENT_JUPYTER_TOKEN_FILE are needed")
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("APPDATA", t.TempDir())
	t.Setenv("LOCALAPPDATA", t.TempDir())
	c := jupyter.NewClient(jupyter.OptionsFrom(config.Config{JupyterURL: url, JupyterToken: strings.TrimSpace(string(raw)),
		JupyterVerifyTLS: true}))
	folder := fmt.Sprintf("go-tests/kernel-%d", time.Now().UnixNano())
	nb := folder + "/analysis.ipynb"
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if err := c.EnsureDir(ctx, folder); err != nil {
		t.Fatal(err)
	}
	id, err := c.Session(ctx, nb)
	if err != nil {
		t.Fatal(err)
	}
	e := &liveEnv{t: t, client: c, k: &adapter{c: c, kernel: id},
		root: fmt.Sprintf("~/.chemassistent-g3test-%d", time.Now().UnixNano())}
	e.rt = New(e.k, Options{Tag: liveTag, Root: e.root})
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		// remove the throwaway release folder from the server (kernel side)
		_, _ = e.k.Execute(ctx, "import os, shutil\nshutil.rmtree(os.path.expanduser("+pyStr(e.root)+"), ignore_errors=True)",
			ExecOptions{Silent: true})
		_ = c.CloseSession(ctx, nb)
		_ = c.Shutdown(ctx, id)
		_ = c.Delete(ctx, folder)
	})
	return e
}

type eln struct{ url, user, pass string }

func liveELN(t *testing.T) eln {
	t.Helper()
	if os.Getenv("CHEMASSISTENT_ELN") != "1" {
		t.Skip("set CHEMASSISTENT_ELN=1 for the live tests that log in to the ELN")
	}
	path := os.Getenv("CHEMASSISTENT_ELN_CONFIG")
	if path == "" {
		home, _ := os.UserHomeDir()
		path = filepath.Join(home, "Deveolop/KIT/chemotionapi/tests/config.json")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]string
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	e := eln{url: m["ELN_URL"], user: m["ELN_USER"], pass: m["ELN_PASS"]}
	if u := os.Getenv("CHEMASSISTENT_ELN_URL"); u != "" {
		e.url = u
	}
	if e.url == "" || e.pass == "" {
		t.Fatal("the ELN config lacks ELN_URL or ELN_PASS")
	}
	return e
}

func (e eln) request(code string) Request {
	return Request{URL: e.url, User: e.user, Password: e.pass, VerifyTLS: true, Code: code, Timeout: 2 * time.Minute}
}

// pieces writes s as a Python expression that builds it at run time, so that the snippet's own
// source never holds s.
func pieces(s string) string {
	var parts []string
	for len(s) > 0 {
		n := 3
		if len(s) < n {
			n = len(s)
		}
		parts = append(parts, pyStr(s[:n]))
		s = s[n:]
	}
	return `"".join([` + strings.Join(parts, ", ") + `])`
}

// scanSnippet looks for the needles in everything the kernel's garbage collector tracks (dict keys
// and values, list/tuple/set items, attributes) plus __main__, globals() and linecache; the answer
// is the list of places where one was found. The snippet's own needle list is left out.
func scanSnippet(needles ...string) string {
	exprs := make([]string, len(needles))
	for i, n := range needles {
		exprs[i] = pieces(n)
	}
	return `import gc, sys, linecache
import __main__
gc.collect()  # namespaces of earlier snippets are cycles: they may still hold their own needles
_needles = [` + strings.Join(exprs, ", ") + `]
_skip = {id(_needles), id(globals())}
def _hit(value):
    if isinstance(value, str):
        return any(n in value for n in _needles)
    if isinstance(value, (bytes, bytearray)):
        return any(n.encode() in bytes(value) for n in _needles)
    return False
_found = []
def _look(where, items):
    for item in items:
        if _hit(item):
            _found.append(where)
            return
for _obj in gc.get_objects():
    if id(_obj) in _skip or _obj is _found:
        continue
    try:
        if isinstance(_obj, dict):
            _look("dict " + str(list(_obj)[:3])[:60], list(_obj.keys()) + list(_obj.values()))
        elif isinstance(_obj, (list, tuple, set, frozenset)):
            _look(type(_obj).__name__, list(_obj))
    except Exception:
        pass
for _name, _entry in list(linecache.cache.items()):
    _look("linecache " + str(_name), list(_entry[2] or ()) if len(_entry) > 2 else [])
_look("__main__", list(vars(__main__).values()))
result = {"found": sorted(set(_found)), "objects": len(gc.get_objects())}
`
}

func TestLiveHelpersNeedNoCredentials(t *testing.T) {
	e := liveJupyter(t)
	ctx := context.Background()
	for _, row := range astTable {
		if err := e.rt.CheckCode(ctx, row.code); (err == nil) != row.ok {
			t.Errorf("CheckCode(%q) = %v, want ok=%v", row.code, err, row.ok)
		}
	}
	if ok, why, err := e.rt.ReadOnly(ctx, "result = instance.get_root_collection()"); !ok || why != "" || err != nil {
		t.Fatal(ok, why, err)
	}
	if ok, why, err := e.rt.ReadOnly(ctx, "sample.save()"); ok || why == "" || err != nil {
		t.Fatal(ok, why, err)
	}
	// none of this logged in, provisioned or imported chemotion_api
	rep, err := e.k.Execute(ctx, "import sys\nresult_ok = 'chemotion_api' not in sys.modules", ExecOptions{Silent: true,
		UserExpressions: map[string]string{"r": "result_ok"}})
	if err != nil || string(rep.UserExpressions["r"].Data["text/plain"]) != `"True"` && !strings.Contains(string(rep.UserExpressions["r"].Data["text/plain"]), "True") {
		t.Fatalf("%+v %v", rep, err)
	}
}

func TestLiveRunAndCredentialsStayOutOfTheKernel(t *testing.T) {
	e := liveJupyter(t)
	login := liveELN(t)
	ctx := context.Background()
	start := time.Now()
	info, err := e.rt.Provision(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("provisioned %s (cached=%v, %.1fs, python %s)", liveTag, info.Cached, info.Seconds, info.Python)

	res := e.rt.Run(ctx, login.request("result = {'type': type(instance).__name__, 'id': id(instance)}"))
	if !res.OK {
		t.Fatalf("%+v", res)
	}
	var first struct {
		Type string `json:"type"`
		ID   int64  `json:"id"`
	}
	if err := json.Unmarshal(res.Result, &first); err != nil || first.Type != "Instance" {
		t.Fatalf("%s %v", res.Result, err)
	}
	// the same credentials: the kernel keeps its login (a hash match), no new Instance
	res = e.rt.Run(ctx, login.request("result = id(instance)"))
	if !res.OK || string(res.Result) != fmt.Sprint(first.ID) {
		t.Fatalf("login was not kept: %+v (first %d)", res, first.ID)
	}
	// a clean namespace per snippet
	e.rt.Run(ctx, login.request("leftover = 1"))
	res = e.rt.Run(ctx, login.request("result = leftover"))
	if res.OK || !strings.Contains(res.Error, "NameError") {
		t.Fatalf("%+v", res)
	}

	// control: the scan does find a password that a snippet leaves in __main__
	res = e.rt.Run(ctx, login.request("import __main__\n__main__.leak = ["+pieces(login.pass)+"]\nresult = 1"))
	if !res.OK {
		t.Fatalf("%+v", res)
	}
	res = e.rt.Run(ctx, login.request(scanSnippet(login.pass)))
	if !res.OK || strings.Contains(string(res.Result), `"found": []`) {
		t.Fatalf("the scan does not find a planted password: %+v", res)
	}
	res = e.rt.Run(ctx, login.request("import __main__\ndel __main__.leak\nresult = 1"))
	if !res.OK {
		t.Fatalf("%+v", res)
	}

	// the credentials are not in the kernel: not in __main__, globals(), linecache, anything gc tracks
	// (an ELN token that was refused in favour of the password is looked for too)
	fakeToken := "tok-fake-" + fmt.Sprint(time.Now().UnixNano())
	req := login.request(scanSnippet(login.pass, fakeToken))
	req.Token = fakeToken // refused by the ELN: the password logs in
	res = e.rt.Run(ctx, req)
	if !res.OK {
		t.Fatalf("scan: %+v", res)
	}
	var scan struct {
		Found   []string `json:"found"`
		Objects int      `json:"objects"`
	}
	if err := json.Unmarshal(res.Result, &scan); err != nil {
		t.Fatal(err)
	}
	t.Logf("scanned %d gc objects: found %v", scan.Objects, scan.Found)
	if len(scan.Found) != 0 {
		t.Fatalf("a credential is still in the kernel: %v", scan.Found)
	}
	// the same scan for the base64 payload the login cell carried (its first bytes)
	b, _ := json.Marshal(map[string]any{"password": login.pass, "token": fakeToken, "url": login.url,
		"user": login.user, "verify_tls": true})
	prefix := base64.StdEncoding.EncodeToString(b)[:40]
	res = e.rt.Run(ctx, req2(login, fakeToken, scanSnippet(prefix)))
	if !res.OK {
		t.Fatalf("scan: %+v", res)
	}
	_ = json.Unmarshal(res.Result, &scan)
	if len(scan.Found) != 0 {
		t.Fatalf("the login payload is still in the kernel: %v", scan.Found)
	}

	// the ELN drops the session: the next run logs in again by itself
	res = e.rt.Run(ctx, login.request("instance._con.reset_bearer_token()\nresult = 1"))
	if !res.OK {
		t.Fatalf("%+v", res)
	}
	res = e.rt.Run(ctx, login.request("result = [id(instance), instance.get_root_collection().id is not None]"))
	if !res.OK || strings.HasPrefix(string(res.Result), fmt.Sprintf("[%d,", first.ID)) {
		t.Fatalf("no new login after the session was dropped: %+v", res)
	}
	// a wrong password: Python's text, and the old login is not reused
	bad := login.request("result = 1")
	bad.Password = login.pass + "x"
	res = e.rt.Run(ctx, bad)
	if res.OK || res.Error != "Login to Chemotion failed: check the API token or user and password in the settings." {
		t.Fatalf("%+v", res)
	}
	if res = e.rt.Run(ctx, login.request("result = 2")); !res.OK || string(res.Result) != "2" {
		t.Fatalf("%+v", res)
	}
	t.Logf("live run took %s", time.Since(start).Round(time.Millisecond))
}

func req2(e eln, token, code string) Request {
	r := e.request(code)
	r.Token = token
	return r
}
