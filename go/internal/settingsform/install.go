package settingsform

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/apiversions"
	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
	"github.com/StarmanMartin/ChemAssistent/go/internal/jupyter"
	"github.com/StarmanMartin/ChemAssistent/go/internal/kernel"
	"github.com/StarmanMartin/ChemAssistent/go/internal/paths"
)

// NoJupyterText is what Install answers without a JupyterLab: the release goes there.
const NoJupyterText = "Installing needs JupyterLab: set its URL and token or password on the JupyterLab tab first. " +
	"The release is installed on that server, in its own folder, and the assistant's reference is built from it."

// InstallNotebook is the notebook (below the user's JupyterLab folder) whose kernel installs a release.
const InstallNotebook = "install-chemotion-api.ipynb"

// CheckNotebook is the notebook whose kernel checks the code of a training export.
const CheckNotebook = "export-check.ipynb"

// InstallOptions say which release goes where.
type InstallOptions struct {
	// Config holds the JupyterLab settings of the form.
	Config config.Config
	// Tag is the release to install (apiversions.Usable).
	Tag string
	// Workspace is the assistant's workspace folder; "" = paths.WorkspaceDir().
	Workspace string
	// Progress is told what happens (called from the installing goroutine).
	Progress func(text string)
	// Open starts the kernel that installs; nil = a session on InstallNotebook of the Jupyter server.
	// The returned function ends it again.
	Open func(ctx context.Context) (kernel.Kernel, func(), error)
	// HTTP and ArchiveURL redirect the release archive's download (tests).
	HTTP       *http.Client
	ArchiveURL string
}

// Install puts a chemotionapi release onto the Jupyter server (pip --target in a kernel, T1) and into
// the workspace (skills, docs, CHEMOTION_API.md, the tag) — what setup_workspace.sh did locally. The text
// is the message for the settings; ok says whether it worked. Call it in a goroutine.
func Install(ctx context.Context, o InstallOptions) (ok bool, text string) {
	progress := o.Progress
	if progress == nil {
		progress = func(string) {}
	}
	if !apiversions.Usable(o.Tag) {
		return false, fmt.Sprintf("%q is no chemotionapi version (they start with v and three digits).", o.Tag)
	}
	open := o.Open
	if open == nil {
		if !o.Config.Jupyter() {
			return false, NoJupyterText
		}
		open = func(ctx context.Context) (kernel.Kernel, func(), error) {
			return openJupyterKernel(ctx, o.Config, InstallNotebook)
		}
	}
	workspace := o.Workspace
	if workspace == "" {
		workspace = paths.WorkspaceDir()
	}
	label := o.Tag
	progress(fmt.Sprintf("Starting a kernel on JupyterLab to install chemotion_api %s...", label))
	k, closeKernel, err := open(ctx)
	if err != nil {
		return false, fmt.Sprintf("Installing %s failed: %v", label, err)
	}
	defer func() {
		shutdown, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
		defer cancel()
		if closeKernel != nil {
			closeKernel()
		} else {
			_ = k.Shutdown(shutdown)
		}
	}()
	wait := time.Duration(o.Config.RestartWait) * time.Second
	rt := kernel.New(k, kernel.Options{Tag: o.Tag, RestartWait: wait})
	progress(fmt.Sprintf("Installing chemotion_api %s in JupyterLab, this takes a minute...", label))
	info, err := rt.Provision(ctx)
	if err != nil {
		return false, fmt.Sprintf("Installing %s failed: %v", label, err)
	}
	progress(fmt.Sprintf("Building the API reference of %s...", label))
	ws, err := kernel.ProvisionWorkspace(ctx, kernel.WorkspaceOptions{
		Dir: workspace, Tag: o.Tag, Reference: rt.APIReference, HTTP: o.HTTP, URL: o.ArchiveURL})
	if err != nil {
		return false, fmt.Sprintf("Installing %s failed: %v", label, err)
	}
	where := "on the JupyterLab server"
	if info.Cached {
		where = "on the JupyterLab server (already there)"
	}
	return true, fmt.Sprintf("chemotionapi %s installed %s; the assistant's reference and skills (%d) are updated. "+
		"Applies to the next snippet and the next conversation.", label, where, ws.Skills)
}

// openJupyterKernel is a session on <folder>/<name> (created when missing) as a kernel.Kernel.
func openJupyterKernel(ctx context.Context, cfg config.Config, name string) (kernel.Kernel, func(), error) {
	client := jupyter.NewClient(jupyter.OptionsFrom(cfg))
	folder := cfg.JupyterFolder
	if err := client.EnsureDir(ctx, folder); err != nil {
		return nil, nil, err
	}
	notebook := folder + "/" + name
	m, err := client.Get(ctx, notebook, false, "")
	if err != nil {
		return nil, nil, err
	}
	if m == nil {
		err := client.WriteNotebook(ctx, notebook, map[string]any{
			"cells": []map[string]any{{"cell_type": "markdown", "metadata": map[string]any{},
				"source": "# ChemAssistent settings\n\nThe settings run their helpers (installing chemotion_api, checking the training export) in the kernel of this notebook. It is not meant to be edited."}},
			"metadata": map[string]any{
				"kernelspec":    map[string]any{"name": jupyter.KernelName, "display_name": "Python 3", "language": "python"},
				"language_info": map[string]any{"name": "python"}},
			"nbformat": 4, "nbformat_minor": 5})
		if err != nil {
			return nil, nil, err
		}
	}
	id, err := client.Session(ctx, notebook)
	if err != nil {
		return nil, nil, err
	}
	a := &jupyterKernel{client: client, id: id, notebook: notebook}
	return a, func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		_ = a.Shutdown(ctx)
	}, nil
}

// jupyterKernel is a Jupyter session as a kernel.Kernel (the executor has the same for conversations).
type jupyterKernel struct {
	client   *jupyter.Client
	id       string
	notebook string
}

func (a *jupyterKernel) Execute(ctx context.Context, code string, opts kernel.ExecOptions) (kernel.Reply, error) {
	out, err := a.client.Execute(ctx, a.id, code, jupyter.ExecuteOptions{
		Grace: time.Second, Silent: opts.Silent, NoHistory: !opts.StoreHistory, UserExpressions: opts.UserExpressions})
	if err != nil {
		return kernel.Reply{}, err
	}
	reply := kernel.Reply{Status: "ok", Text: out.Stdout, Outputs: out.Outputs, ExecutionCount: out.ExecutionCount}
	if !out.OK {
		reply.Status = "error"
		name, value := out.ErrName, out.ErrValue
		if name == "" && value == "" {
			value = out.Error
		}
		reply.Error = &kernel.ExecError{Name: name, Value: value, Traceback: out.Error}
	}
	if len(out.UserExpressions) > 0 {
		reply.UserExpressions = map[string]kernel.Expression{}
		for name, e := range out.UserExpressions {
			reply.UserExpressions[name] = kernel.Expression{Status: e.Status, Data: e.Data, ErrName: e.EName, ErrValue: e.EValue}
		}
	}
	return reply, nil
}

func (a *jupyterKernel) Interrupt(ctx context.Context) error { return a.client.Interrupt(ctx, a.id) }
func (a *jupyterKernel) Restart(ctx context.Context) error   { return a.client.Restart(ctx, a.id) }

func (a *jupyterKernel) Shutdown(ctx context.Context) error {
	first := a.client.CloseSession(ctx, a.notebook)
	if err := a.client.Shutdown(ctx, a.id); err != nil && first == nil {
		first = err
	}
	return first
}
