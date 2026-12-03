package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/jupytercontainer"
)

// runJupyterContainer is `chem-assistent jupyter-container start|stop|status|remove [--engine E]
// [--port N] [--image REF] [--volume]` (T17: the installers' optional local JupyterLab).
func runJupyterContainer(args []string) int {
	return jupyterContainerMain(args, os.Stdout, os.Stderr)
}

func jupyterContainerMain(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("jupyter-container", flag.ContinueOnError)
	fs.SetOutput(stderr)
	o := jupytercontainer.Options{Out: stdout}
	fs.StringVar(&o.Engine, "engine", "", "docker or podman (default: docker, else podman)")
	fs.IntVar(&o.Port, "port", 0, fmt.Sprintf("localhost port (default %d)", jupytercontainer.DefaultPort))
	fs.StringVar(&o.Image, "image", "", "image to use instead of the pinned one")
	fs.BoolVar(&o.Volume, "volume", false, "remove: also delete the volume with the analysis files")
	// CHEMASSISTENT_JUPYTER_WAIT_S shortens the wait for the server (the installer tests have no server).
	if sec, err := strconv.Atoi(os.Getenv("CHEMASSISTENT_JUPYTER_WAIT_S")); err == nil && sec > 0 {
		o.WaitTimeout = time.Duration(sec) * time.Second
	}
	usage := "usage: chem-assistent jupyter-container start|stop|status|remove [--engine docker|podman] [--port N] [--image REF] [--volume]"
	if len(args) == 0 {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	action := args[0]
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	var err error
	switch action {
	case "start":
		err = jupytercontainer.Start(ctx, o)
	case "stop":
		err = jupytercontainer.Stop(ctx, o)
	case "status":
		_, err = jupytercontainer.Status(ctx, o)
	case "remove":
		err = jupytercontainer.Remove(ctx, o)
	default:
		fmt.Fprintln(stderr, usage)
		return 2
	}
	if err != nil {
		fmt.Fprintln(stderr, "Error:", err)
		return 1
	}
	return 0
}
