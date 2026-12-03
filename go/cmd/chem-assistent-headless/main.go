// Command chem-assistent-headless is the assistant without a window: JSON lines on stdin and stdout
// (see package headless). The Python package `chemassistent` starts it. Built without cgo; it never
// starts Python (the code the assistant writes runs in a JupyterLab kernel).
//
//	chem-assistent-headless            serve the protocol on stdin/stdout (logs go to stderr)
//	chem-assistent-headless --version  print the version
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/StarmanMartin/ChemAssistent/go/internal/headless"
)

// Version is set at build time (-ldflags "-X main.Version=...").
var Version = "dev"

func main() { os.Exit(run(os.Args[1:])) }

func run(args []string) int {
	if len(args) > 1 || (len(args) == 1 && args[0] != "--version" && args[0] != "version") {
		fmt.Fprintln(os.Stderr, "usage: chem-assistent-headless [--version]\nWithout arguments it speaks the headless protocol on stdin/stdout.")
		return 2
	}
	if len(args) == 1 {
		fmt.Println(Version)
		return 0
	}
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// stdout carries only protocol lines: anything else that prints to os.Stdout goes to stderr.
	out := os.Stdout
	os.Stdout = os.Stderr
	server := headless.NewServer(headless.Deps{Version: Version, Log: logger}, out)
	return server.Run(ctx, os.Stdin)
}
