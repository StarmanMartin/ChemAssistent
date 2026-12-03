//go:build !windows

package jupytercontainer

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
	"github.com/StarmanMartin/ChemAssistent/go/internal/keystore/keystoretest"
)

// fakeEngine is a shell script standing in for docker/podman: it logs its arguments, answers
// `container inspect` from inspect.json (else "No such container"), `image inspect` only after a
// `build` (whose stdin, the Dockerfile, goes to dockerfile.log) and succeeds for everything else.
type fakeEngine struct {
	dir  string
	path string
}

func newEngine(t *testing.T, name string) *fakeEngine {
	t.Helper()
	dir := t.TempDir()
	script := `#!/bin/sh
echo "$*" >> "` + dir + `/argv.log"
echo "$JUPYTER_TOKEN" >> "` + dir + `/token.log"
if [ "$1 $2" = "image inspect" ]; then
  [ -f "` + dir + `/image.ok" ] && exit 0
  echo "Error: No such image: $3" >&2
  exit 1
fi
if [ "$1" = "build" ]; then
  cat > "` + dir + `/dockerfile.log"
  touch "` + dir + `/image.ok"
  exit 0
fi
if [ "$1 $2" = "container inspect" ]; then
  if [ -f "` + dir + `/inspect.json" ]; then cat "` + dir + `/inspect.json"; exit 0; fi
  echo "Error: No such container: $3" >&2
  exit 1
fi
exit 0
`
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return &fakeEngine{dir: dir, path: path}
}

func (e *fakeEngine) calls(t *testing.T) []string {
	data, err := os.ReadFile(filepath.Join(e.dir, "argv.log"))
	if err != nil {
		return nil
	}
	return strings.Split(strings.TrimSpace(string(data)), "\n")
}

// tokens are the JUPYTER_TOKEN values the engine process saw, one per call.
func (e *fakeEngine) tokens(t *testing.T) []string {
	data, _ := os.ReadFile(filepath.Join(e.dir, "token.log"))
	return strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
}

func (e *fakeEngine) seed(t *testing.T, json string) {
	if err := os.WriteFile(filepath.Join(e.dir, "inspect.json"), []byte(json), 0o644); err != nil {
		t.Fatal(err)
	}
}

func setup(t *testing.T) *keystoretest.Fake {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("APPDATA", t.TempDir())
	t.Setenv("LOCALAPPDATA", t.TempDir())
	config.ResetForTest()
	t.Cleanup(config.ResetForTest)
	fake := keystoretest.Install(t)
	if err := config.EnsureExampleConfig(); err != nil {
		t.Fatal(err)
	}
	return fake
}

// server answers /api/status only with the right token.
func server(t *testing.T, token string) int {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/status" && r.Header.Get("Authorization") == "token "+token {
			w.Write([]byte(`{"started":"x"}`))
			return
		}
		http.Error(w, "no", http.StatusForbidden)
	}))
	t.Cleanup(ts.Close)
	u, _ := url.Parse(ts.URL)
	port, _ := strconv.Atoi(u.Port())
	return port
}

type fixedRand struct{}

func (fixedRand) Read(b []byte) (int, error) {
	for i := range b {
		b[i] = byte(i)
	}
	return len(b), nil
}

const fixedToken = "000102030405060708090a0b0c0d0e0f1011121314151617"

func opts(e *fakeEngine, name string) (Options, *bytes.Buffer) {
	var out bytes.Buffer
	return Options{
		Engine: name,
		GOOS:   "linux",
		Out:    &out,
		Rand:   fixedRand{},
		Poll:   time.Millisecond,
		Find: func(n string) string {
			if n == name {
				return e.path
			}
			return ""
		},
		WaitTimeout: 2 * time.Second,
	}, &out
}

func TestRunArgsPerOS(t *testing.T) {
	linux := strings.Join(RunArgs("linux", "img", 8899), " ")
	want := "run -d --name chem-assistent-jupyter --restart unless-stopped -v chem-assistent-jupyter:/home/jovyan/work -e JUPYTER_TOKEN --network host img start-notebook.py " +
		"--ServerApp.root_dir=/home/jovyan/work --ServerApp.allow_remote_access=False --ServerApp.ip=127.0.0.1 --ServerApp.port=8899 --ServerApp.port_retries=0"
	if linux != want {
		t.Errorf("linux:\n got %s\nwant %s", linux, want)
	}
	for _, goos := range []string{"windows", "darwin"} {
		got := strings.Join(RunArgs(goos, "img", 8899), " ")
		want := "run -d --name chem-assistent-jupyter --restart unless-stopped -v chem-assistent-jupyter:/home/jovyan/work -e JUPYTER_TOKEN -p 127.0.0.1:8899:8888 img start-notebook.py " +
			"--ServerApp.root_dir=/home/jovyan/work --ServerApp.allow_remote_access=False"
		if got != want {
			t.Errorf("%s:\n got %s\nwant %s", goos, got, want)
		}
	}
	if !strings.Contains(BaseImage, "@sha256:") {
		t.Error("the image is not pinned by digest")
	}
}

func TestStartNewContainerBothEngines(t *testing.T) {
	for _, name := range []string{"docker", "podman"} {
		t.Run(name, func(t *testing.T) {
			fake := setup(t)
			e := newEngine(t, name)
			port := server(t, fixedToken)
			o, out := opts(e, name)
			o.Port = port
			if err := Start(context.Background(), o); err != nil {
				t.Fatal(err)
			}
			calls := e.calls(t)
			image := LocalImage()
			if len(calls) != 4 || calls[0] != "container inspect chem-assistent-jupyter" ||
				calls[1] != "image inspect "+image || calls[2] != "build -t "+image+" -" {
				t.Fatalf("calls: %q", calls)
			}
			if want := strings.Join(RunArgs("linux", image, port), " "); calls[3] != want {
				t.Errorf("run:\n got %s\nwant %s", calls[3], want)
			}
			dockerfile, _ := os.ReadFile(filepath.Join(e.dir, "dockerfile.log"))
			if string(dockerfile) != Dockerfile || !strings.HasPrefix(Dockerfile, "FROM "+BaseImage+"\n") ||
				!strings.Contains(Dockerfile, "python=3.14") || !strings.Contains(Dockerfile, "--name python3") {
				t.Errorf("build got the Dockerfile %q", dockerfile)
			}
			if strings.Contains(strings.Join(calls, "\n"), fixedToken) {
				t.Error("the token is in an argument list")
			}
			if tk := e.tokens(t); len(tk) != 4 || tk[3] != fixedToken || tk[2] != "" {
				t.Errorf("JUPYTER_TOKEN in the engine's environment: %q", tk)
			}
			raw := config.ReadRawConfig(config.Options{Retry: true})
			if raw.Str("jupyter_url") != fmt.Sprintf("http://127.0.0.1:%d/", port) || raw.Str("jupyter_token") != fixedToken {
				t.Errorf("config: %q %q", raw.Str("jupyter_url"), raw.Str("jupyter_token"))
			}
			// the token is in the keyring, not in the file
			file, _ := os.ReadFile(filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "chem-assistent", "config.json"))
			if strings.Contains(string(file), fixedToken) {
				t.Error("the token is in config.json")
			}
			_ = fake
			if strings.Contains(out.String(), "host.docker.internal") {
				t.Error("linux needs no host note")
			}
		})
	}
}

func TestStartWindowsMapsPortAndNotes(t *testing.T) {
	setup(t)
	e := newEngine(t, "podman")
	port := server(t, fixedToken)
	o, out := opts(e, "podman")
	o.GOOS, o.Port = "windows", port
	if err := Start(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	run := e.calls(t)[3]
	if !strings.Contains(run, fmt.Sprintf("-p 127.0.0.1:%d:8888", port)) || strings.Contains(run, "--network") {
		t.Errorf("run: %s", run)
	}
	if !strings.Contains(out.String(), "host.containers.internal") {
		t.Errorf("note missing: %s", out)
	}
}

func inspectJSON(running bool, port int, token string) string {
	return fmt.Sprintf(`[{"State":{"Running":%t},"Config":{"Image":"img","Env":["PATH=/x","JUPYTER_TOKEN=%s"],"Cmd":["--ServerApp.ip=127.0.0.1","--ServerApp.port=%d"]},"HostConfig":{}}]`, running, token, port)
}

func TestStartExistingKeepsToken(t *testing.T) {
	setup(t)
	e := newEngine(t, "docker")
	port := server(t, "oldtoken")
	e.seed(t, inspectJSON(false, port, "oldtoken"))
	o, _ := opts(e, "docker")
	if err := Start(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	if calls := e.calls(t); len(calls) != 2 || calls[1] != "start chem-assistent-jupyter" {
		t.Fatalf("calls: %q", calls)
	}
	raw := config.ReadRawConfig(config.Options{Retry: true})
	if raw.Str("jupyter_token") != "oldtoken" || raw.Str("jupyter_url") != fmt.Sprintf("http://127.0.0.1:%d/", port) {
		t.Errorf("config: %q %q", raw.Str("jupyter_url"), raw.Str("jupyter_token"))
	}
	// a different explicit port is refused
	o.Port = port + 1
	if err := Start(context.Background(), o); err == nil || !strings.Contains(err.Error(), "remove") {
		t.Errorf("port change: %v", err)
	}
}

func TestStartRefusedWithKeyringProblem(t *testing.T) {
	fake := setup(t)
	e := newEngine(t, "docker")
	// save once with the keyring so that the file carries the marker, then break the keyring
	raw := config.ReadRawConfig(config.Options{})
	raw.Set("jupyter_token", "x")
	if err := config.SaveRawConfig(raw.Map); err != nil {
		t.Fatal(err)
	}
	config.ResetForTest()
	fake.SetFail(true)
	o, _ := opts(e, "docker")
	err := Start(context.Background(), o)
	if err == nil || !strings.Contains(err.Error(), "keyring") {
		t.Fatalf("err: %v", err)
	}
	if calls := e.calls(t); len(calls) != 0 {
		t.Errorf("the engine ran: %q", calls)
	}
}

func TestStartTimeout(t *testing.T) {
	setup(t)
	e := newEngine(t, "docker")
	port := server(t, "other") // wrong token: always 403
	o, _ := opts(e, "docker")
	o.Port, o.WaitTimeout = port, 50*time.Millisecond
	err := Start(context.Background(), o)
	if err == nil || !strings.Contains(err.Error(), "did not answer") {
		t.Fatalf("err: %v", err)
	}
}

func TestStopStatusRemove(t *testing.T) {
	setup(t)
	e := newEngine(t, "docker")
	o, out := opts(e, "docker")
	ctx := context.Background()
	if s, err := Status(ctx, o); err != nil || s != "absent" {
		t.Fatalf("absent: %q %v", s, err)
	}
	e.seed(t, inspectJSON(true, 8899, "t"))
	if s, _ := Status(ctx, o); s != "running" || !strings.Contains(out.String(), "running http://127.0.0.1:8899/") {
		t.Errorf("running: %q %s", s, out)
	}
	if err := Stop(ctx, o); err != nil {
		t.Fatal(err)
	}
	e.seed(t, inspectJSON(false, 8899, "t"))
	if s, _ := Status(ctx, o); s != "stopped" {
		t.Errorf("stopped: %q", s)
	}
	if err := Remove(ctx, o); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(e.calls(t), "\n")
	if !strings.Contains(joined, "stop chem-assistent-jupyter") || !strings.Contains(joined, "rm -f chem-assistent-jupyter") {
		t.Errorf("calls:\n%s", joined)
	}
	if strings.Contains(joined, "volume") {
		t.Errorf("the volume was touched without --volume:\n%s", joined)
	}
	o.Volume = true
	if err := Remove(ctx, o); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(e.calls(t), "\n"), "volume rm -f chem-assistent-jupyter") {
		t.Error("--volume did not remove the volume")
	}
}

func TestEngineChoice(t *testing.T) {
	setup(t)
	e := newEngine(t, "podman")
	var out bytes.Buffer
	// no --engine: docker missing, podman found
	o := Options{Out: &out, Find: func(n string) string {
		if n == "podman" {
			return e.path
		}
		return ""
	}}
	if s, err := Status(context.Background(), o); err != nil || s != "absent" {
		t.Fatalf("%q %v", s, err)
	}
	// none at all
	o.Find = func(string) string { return "" }
	if _, err := Status(context.Background(), o); err != ErrNoEngine {
		t.Errorf("err: %v", err)
	}
	o.Engine = "lxc"
	if _, err := Status(context.Background(), o); err == nil {
		t.Error("unknown engine accepted")
	}
}

func TestLocalImageIsBuiltOnceAndAnImageFlagBuildsNothing(t *testing.T) {
	setup(t)
	e := newEngine(t, "docker")
	if err := os.WriteFile(filepath.Join(e.dir, "image.ok"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	port := server(t, fixedToken)
	o, _ := opts(e, "docker")
	o.Port = port
	if err := Start(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	if calls := e.calls(t); len(calls) != 3 || calls[1] != "image inspect "+LocalImage() || strings.HasPrefix(calls[2], "build") {
		t.Fatalf("an existing image was built again: %q", calls)
	}

	setup(t)
	e = newEngine(t, "docker")
	o, _ = opts(e, "docker")
	o.Port, o.Image = port, "mine:1"
	if err := Start(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	calls := e.calls(t)
	if len(calls) != 2 || !strings.Contains(calls[1], " mine:1 start-notebook.py ") {
		t.Fatalf("--image: %q", calls)
	}
	if !regexp.MustCompile(`^chem-assistent-jupyter:[0-9a-f]{12}$`).MatchString(LocalImage()) {
		t.Fatal(LocalImage())
	}
}
