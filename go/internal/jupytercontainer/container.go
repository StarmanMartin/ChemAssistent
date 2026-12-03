// Package jupytercontainer sets up the optional local JupyterLab of the installers (owner T17): one
// Docker or Podman container from a pinned quay.io/jupyter image, bound to localhost, with a random
// token that goes into the app config (jupyter_url, jupyter_token) like the settings' JupyterLab
// section would write it.
//
// Programs are started only here, through os/exec with an argument list (never a shell): the container
// engine. The package never runs Python; the image does, inside the container, as any JupyterLab.
package jupytercontainer

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
	"github.com/StarmanMartin/ChemAssistent/go/internal/progs"
)

const (
	// Name is the container's name and also the named volume's.
	Name = "chem-assistent-jupyter"
	// BaseImage is quay.io/jupyter/minimal-notebook (JupyterLab 4 on Python 3.13) of 2026-11-30,
	// pinned by the digest of its multi-platform index (amd64 and arm64), so every install gets the
	// same bits. Update both together (docker manifest inspect quay.io/jupyter/minimal-notebook:<tag>).
	// The app runs LocalImage, built from it by Dockerfile.
	BaseImage = "quay.io/jupyter/minimal-notebook:2026-11-30@sha256:a03102ca3d8ebd96984821404d769b46a69126997ae013de2af9242765c62342"
	// ImageRepository is the local image's name; its tag is a hash of Dockerfile (LocalImage).
	ImageRepository = "chem-assistent-jupyter"
	// DefaultPort is the localhost port (not 8888: a JupyterLab of the user's own may use that).
	DefaultPort = 8899
	// WorkDir is where the volume is mounted and the server's root folder.
	WorkDir = "/home/jovyan/work"
	// StartCommand is the Jupyter Docker Stacks images' server start (their CMD).
	StartCommand = "start-notebook.py"
	// ContainerPort is the port inside the container when it is mapped (Windows, macOS).
	ContainerPort = 8888
	// WaitTimeout is how long start waits for the server to answer.
	WaitTimeout = 3 * time.Minute

	tokenEnv = "JUPYTER_TOKEN"
	portArg  = "--ServerApp.port="
)

// Options of the commands; the zero value is the real program.
type Options struct {
	// Engine is "docker" or "podman"; "" = docker, else podman.
	Engine string
	// Port is the localhost port (0 = DefaultPort, or the existing container's).
	Port int
	// Image replaces LocalImage (nothing is built then).
	Image string
	// Volume makes Remove delete the volume too.
	Volume bool
	// GOOS decides how the port is published (default runtime.GOOS): "linux" uses the host network.
	GOOS string
	// Out gets the messages (default discards).
	Out io.Writer
	// WaitTimeout (default WaitTimeout) and HTTP (default a client with a short timeout) are for the
	// readiness check; Rand (default crypto/rand) makes the token; Find (default progs.Find) locates
	// the engine's program.
	WaitTimeout time.Duration
	HTTP        *http.Client
	Rand        io.Reader
	Find        func(string) string
	// Poll is the pause between readiness checks (default 1 s).
	Poll time.Duration
}

type runner struct {
	Options
	program string
	engine  string
	ctx     context.Context
}

func (o Options) goos() string {
	if o.GOOS != "" {
		return o.GOOS
	}
	return runtime.GOOS
}

func (o Options) say(format string, args ...any) {
	if o.Out != nil {
		fmt.Fprintf(o.Out, format+"\n", args...)
	}
}

// ErrNoEngine is returned when neither Docker nor Podman is installed.
var ErrNoEngine = errors.New("no container engine found: install Docker (https://docs.docker.com/engine/install/) or Podman (https://podman.io/docs/installation) and run this again")

func newRunner(ctx context.Context, o Options) (*runner, error) {
	find := o.Find
	if find == nil {
		find = progs.Find
	}
	candidates := []string{"docker", "podman"}
	if o.Engine != "" {
		if o.Engine != "docker" && o.Engine != "podman" {
			return nil, fmt.Errorf("unknown engine %q: use docker or podman", o.Engine)
		}
		candidates = []string{o.Engine}
	}
	for _, name := range candidates {
		if path := find(name); path != "" {
			return &runner{Options: o, program: path, engine: name, ctx: ctx}, nil
		}
	}
	if o.Engine != "" {
		return nil, fmt.Errorf("%s was not found on this computer", o.Engine)
	}
	return nil, ErrNoEngine
}

// run starts the engine with args and returns its standard output; a failure carries its message.
func (r *runner) run(args ...string) (string, error) { return r.runEnv(nil, args...) }

// runEnv is run with extra environment variables for the engine process (a secret passed as
// `-e NAME` takes its value from there, so it is not in any argument list).
func (r *runner) runEnv(env []string, args ...string) (string, error) {
	return r.runInput("", env, args...)
}

// runInput is runEnv with stdin (the Dockerfile of `build -t … -`).
func (r *runner) runInput(stdin string, env []string, args ...string) (string, error) {
	cmd := exec.CommandContext(r.ctx, r.program, args...)
	cmd.Env = append(progs.ChildEnv(r.program), env...)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return stdout.String(), &engineError{args: args, msg: msg}
	}
	return stdout.String(), nil
}

type engineError struct {
	args []string
	msg  string
}

func (e *engineError) Error() string {
	sub := ""
	if len(e.args) > 0 {
		sub = " " + e.args[0]
	}
	return fmt.Sprintf("the container engine failed%s: %s", sub, e.msg)
}

// state is what `inspect` says about the container.
type state struct {
	Exists  bool
	Running bool
	Token   string
	Port    int
	Image   string
}

func (r *runner) inspect() (state, error) {
	out, err := r.run("container", "inspect", Name)
	if err != nil {
		var ee *engineError
		if errors.As(err, &ee) && isMissing(ee.msg) {
			return state{}, nil
		}
		return state{}, err
	}
	return parseInspect(out)
}

func isMissing(msg string) bool {
	msg = strings.ToLower(msg)
	return strings.Contains(msg, "no such") || strings.Contains(msg, "no container") || strings.Contains(msg, "not found")
}

// parseInspect reads the JSON of `docker|podman container inspect`: the token and the port come from
// the arguments the container was started with (and the published port on Windows/macOS).
func parseInspect(out string) (state, error) {
	var items []struct {
		State struct {
			Running bool
		}
		Config struct {
			Cmd   []string
			Env   []string
			Image string
		}
		Args       []string
		HostConfig struct {
			PortBindings map[string][]struct{ HostPort string }
		}
	}
	if err := json.Unmarshal([]byte(out), &items); err != nil {
		return state{}, fmt.Errorf("cannot read the container description: %v", err)
	}
	if len(items) == 0 {
		return state{}, nil
	}
	it := items[0]
	st := state{Exists: true, Running: it.State.Running, Image: it.Config.Image}
	for _, env := range it.Config.Env {
		if strings.HasPrefix(env, tokenEnv+"=") {
			st.Token = strings.TrimPrefix(env, tokenEnv+"=")
		}
	}
	for _, arg := range append(append([]string{}, it.Config.Cmd...), it.Args...) {
		if strings.HasPrefix(arg, portArg) {
			st.Port, _ = strconv.Atoi(strings.TrimPrefix(arg, portArg))
		}
	}
	if st.Port == 0 {
		for _, binds := range it.HostConfig.PortBindings {
			if len(binds) > 0 {
				st.Port, _ = strconv.Atoi(binds[0].HostPort)
			}
		}
	}
	return st, nil
}

// RunArgs is the argument list of `docker run` for a new container.
// The token is passed as `-e JUPYTER_TOKEN` (name only): its value is in the engine process's
// environment, never in an argument list that `ps` shows.
func RunArgs(goos, image string, port int) []string {
	args := []string{
		"run", "-d",
		"--name", Name,
		"--restart", "unless-stopped",
		"-v", Name + ":" + WorkDir,
		"-e", tokenEnv,
	}
	server := []string{
		"--ServerApp.root_dir=" + WorkDir,
		"--ServerApp.allow_remote_access=False",
	}
	if goos == "linux" {
		// The host network keeps a localhost ELN reachable from the kernel; the server listens on
		// localhost only.
		args = append(args, "--network", "host")
		// port_retries=0: on the host network a busy port (a JupyterLab of the user's own) must fail
		// the start, not move the server to the next free port while the config names this one.
		server = append(server, "--ServerApp.ip=127.0.0.1", portArg+strconv.Itoa(port), "--ServerApp.port_retries=0")
	} else {
		args = append(args, "-p", fmt.Sprintf("127.0.0.1:%d:%d", port, ContainerPort))
	}
	// The image's own start command must come first: arguments after the image replace its CMD
	// (start-notebook.py), and start.sh would try to exec "--ServerApp…" (found in the first real run).
	args = append(args, image, StartCommand)
	return append(args, server...)
}

// URL is the address the app uses.
func URL(port int) string { return fmt.Sprintf("http://127.0.0.1:%d/", port) }

func (o Options) newToken() (string, error) {
	src := o.Rand
	if src == nil {
		src = rand.Reader
	}
	b := make([]byte, 24)
	if _, err := io.ReadFull(src, b); err != nil {
		return "", fmt.Errorf("cannot make a token: %v", err)
	}
	return hex.EncodeToString(b), nil
}

// Start creates the container (or starts the existing one again, keeping its token), saves the URL
// and token in the config and waits until the server answers.
func Start(ctx context.Context, o Options) error {
	r, err := newRunner(ctx, o)
	if err != nil {
		return err
	}
	// Nothing is started while the config cannot be saved (saving would delete the keyring secrets).
	raw := config.ReadRawConfig(config.Options{})
	if raw.KeyringProblem != "" {
		return fmt.Errorf("could not read the system keyring (%s); is it locked? Nothing was started, because the token could not be saved", raw.KeyringProblem)
	}
	st, err := r.inspect()
	if err != nil {
		return err
	}
	port, token := o.Port, ""
	if st.Exists {
		if port != 0 && st.Port != 0 && port != st.Port {
			return fmt.Errorf("the container %s already exists on port %d; run `jupyter-container remove` first to use port %d", Name, st.Port, port)
		}
		if o.Image != "" && st.Image != "" && o.Image != st.Image {
			return fmt.Errorf("the container %s already exists with another image; run `jupyter-container remove` first to use %s", Name, o.Image)
		}
		if st.Port != 0 {
			port = st.Port
		}
		token = st.Token
		if token == "" && raw.Str("jupyter_url") == URL(port) {
			token = raw.Str("jupyter_token")
		}
		if token == "" {
			return fmt.Errorf("the container %s exists but its token is unknown; run `jupyter-container remove` and start again (the volume is kept)", Name)
		}
		if !st.Running {
			o.say("Starting the existing container %s.", Name)
			if _, err := r.run("start", Name); err != nil {
				return err
			}
		} else {
			o.say("The container %s is already running.", Name)
		}
	} else {
		if port == 0 {
			port = DefaultPort
		}
		if token, err = o.newToken(); err != nil {
			return err
		}
		image := o.Image
		if image == "" {
			image = LocalImage()
			if err := r.ensureImage(o, image); err != nil {
				return err
			}
		}
		o.say("Creating the container %s from %s ...", Name, image)
		if _, err := r.runEnv([]string{tokenEnv + "=" + token}, RunArgs(o.goos(), image, port)...); err != nil {
			return err
		}
	}
	url := URL(port)
	raw.Set("jupyter_url", url)
	raw.Set("jupyter_token", token)
	if err := config.SaveRawConfig(raw.Map); err != nil {
		return fmt.Errorf("the container runs, but the config could not be saved: %v", err)
	}
	o.say("Saved jupyter_url %s and the token in the app config (%s).", url, config.StorageLocation())
	if err := o.wait(ctx, url, token); err != nil {
		return err
	}
	o.say("JupyterLab answers at %s.", url)
	if o.goos() != "linux" {
		host := "host.docker.internal"
		if r.engine == "podman" {
			host = "host.containers.internal"
		}
		o.say("Note: from inside the container a Chemotion ELN on this computer's localhost is %s, not localhost.", host)
	}
	return nil
}

// wait polls GET /api/status with the token until the server answers 200.
func (o Options) wait(ctx context.Context, base, token string) error {
	timeout := o.WaitTimeout
	if timeout <= 0 {
		timeout = WaitTimeout
	}
	poll := o.Poll
	if poll <= 0 {
		poll = time.Second
	}
	client := o.HTTP
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Second}
	}
	deadline := time.Now().Add(timeout)
	var last error
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"api/status", nil)
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "token "+token)
		resp, err := client.Do(req)
		if err == nil {
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return nil
			}
			last = fmt.Errorf("HTTP %d", resp.StatusCode)
		} else {
			last = err
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("JupyterLab did not answer at %s within %s (%v); see `docker logs %s`", base, timeout, last, Name)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(poll):
		}
	}
}

// Stop stops the container (it stays, and so does the volume).
func Stop(ctx context.Context, o Options) error {
	r, err := newRunner(ctx, o)
	if err != nil {
		return err
	}
	st, err := r.inspect()
	if err != nil {
		return err
	}
	if !st.Exists {
		o.say("There is no container %s.", Name)
		return nil
	}
	if !st.Running {
		o.say("The container %s is already stopped.", Name)
		return nil
	}
	if _, err := r.run("stop", Name); err != nil {
		return err
	}
	o.say("Stopped %s.", Name)
	return nil
}

// Status prints running, stopped or absent (and the URL when the container exists) and returns that word.
func Status(ctx context.Context, o Options) (string, error) {
	r, err := newRunner(ctx, o)
	if err != nil {
		return "", err
	}
	st, err := r.inspect()
	if err != nil {
		return "", err
	}
	switch {
	case !st.Exists:
		o.say("absent")
		return "absent", nil
	case st.Running:
		o.say("running %s", URL(st.Port))
		return "running", nil
	}
	o.say("stopped %s", URL(st.Port))
	return "stopped", nil
}

// Remove deletes the container; the volume only with Options.Volume. The config keeps jupyter_url.
func Remove(ctx context.Context, o Options) error {
	r, err := newRunner(ctx, o)
	if err != nil {
		return err
	}
	st, err := r.inspect()
	if err != nil {
		return err
	}
	if st.Exists {
		if _, err := r.run("rm", "-f", Name); err != nil {
			return err
		}
		o.say("Removed the container %s.", Name)
	} else {
		o.say("There is no container %s.", Name)
	}
	if o.Volume {
		if _, err := r.run("volume", "rm", "-f", Name); err != nil {
			return err
		}
		o.say("Removed the volume %s (its files are gone).", Name)
	} else {
		o.say("The volume %s (the analysis files) was kept; --volume deletes it.", Name)
	}
	o.say("The settings still name the JupyterLab URL; change them if you do not use it any more.")
	return nil
}

// Dockerfile builds LocalImage: chemotion_api needs Python 3.14 and the Jupyter Docker Stacks images
// have 3.13 (2026-11), so the default kernel "python3" gets its own conda-forge Python 3.14
// environment; JupyterLab itself keeps running on the image's Python. Found in the first real run:
// pip refused every chemotion_api release ("Requires-Python >=3.14").
var Dockerfile = `FROM ` + BaseImage + `
RUN mamba create -y -q -n kernel -c conda-forge python=3.14 ipykernel pip && \
    /opt/conda/envs/kernel/bin/python -m ipykernel install --prefix /opt/conda --name python3 --display-name "Python 3 (ipykernel)" && \
    mamba clean -a -y -q
`

// LocalImage is the image the container runs: ImageRepository tagged with the first 12 hex digits
// of Dockerfile's SHA-256 (a changed Dockerfile is a new image; the old container keeps its own).
func LocalImage() string {
	sum := sha256.Sum256([]byte(Dockerfile))
	return ImageRepository + ":" + hex.EncodeToString(sum[:6])
}

// ensureImage builds image from Dockerfile unless the engine has it (`image inspect`). The build
// downloads BaseImage (about 1 GB) and conda-forge's Python once; the engine runs it, not the app.
func (r *runner) ensureImage(o Options, image string) error {
	if _, err := r.run("image", "inspect", image); err == nil {
		return nil
	}
	o.say("Building the image %s from %s (once; downloads about 1.5 GB, takes a few minutes) ...", image, BaseImage)
	if _, err := r.runInput(Dockerfile, nil, "build", "-t", image, "-"); err != nil {
		return fmt.Errorf("building the image %s failed: %v", image, err)
	}
	return nil
}
