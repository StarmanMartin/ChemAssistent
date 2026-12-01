// Command kernel is the G0 spike "Chemotion kernel runtime": a Go Jupyter client
// that provisions chemotion_api inside a kernel and runs snippets there. It never
// starts Python itself; all Python lives in py/*.py and runs in the kernel.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	tagOld     = "v401.1.1"
	tagLegacy  = "v312.1.1"
	rootDir    = "~/.chemassistent/chemotionapi"
	jobsFolder = "g0spike"
)

func main() {
	tag := flag.String("tag", "v402.0.0", "chemotion_api release for the main kernel")
	root := flag.String("root", rootDir, "release root on the Jupyter host (expanded in the kernel)")
	apiref := flag.Bool("apiref", true, "also build CHEMOTION_API.md")
	multi := flag.Bool("multi", true, "also run the two-kernel demo (v401.1.1 + v312.1.1 import)")
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := demo(ctx, *tag, *root, *apiref, *multi); err != nil {
		fmt.Fprintln(os.Stderr, "FAILED:", err)
		os.Exit(1)
	}
}

func timings(label string, t Timings) {
	keys := make([]string, 0, len(t))
	for k := range t {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Printf("  [%s] %-24s %8.2f s\n", label, k, t[k].Seconds())
	}
}

func demo(ctx context.Context, tag, root string, apiref, multi bool) error {
	token, err := jupyterToken()
	if err != nil {
		return err
	}
	eln, err := loadELN()
	if err != nil {
		return err
	}
	c, err := NewClient(jupyterURL(), token, "", false)
	if err != nil {
		return err
	}
	desc, err := c.Test(ctx)
	if err != nil {
		return err
	}
	fmt.Println("server:", desc, "| ELN login:", eln.loginKind())

	rt := NewRuntime(c, jobsFolder+"/demo", root, tag, "main-"+tag, eln)
	defer rt.Close()
	if err := rt.Start(ctx); err != nil {
		return err
	}
	fmt.Printf("kernel started (%.2fs)\n", rt.T["kernel start"].Seconds())

	p, err := rt.Provision(ctx)
	if err != nil {
		return err
	}
	fmt.Printf("provision %s: cached=%v python=%v in kernel (%.2fs)\n", tag, p["cached"], p["python"], p["seconds"])
	if err := rt.Prepare(ctx); err != nil {
		return err
	}
	fmt.Printf("import+login ok: dist=%v libmagic=%v login=%v\n", rt.Info["dist_version"], rt.Info["libmagic"], rt.Info["login"])

	snippet := "result = [c.label for c in instance.get_root_collection().children]"
	for i, name := range []string{"first", "second"} {
		t0 := time.Now()
		r, err := rt.Run(ctx, snippet, 60*time.Second)
		if err != nil {
			return err
		}
		d := time.Since(t0)
		rt.T[name+" snippet"] = d
		fmt.Printf("snippet %d: ok=%v result=%s err=%q (%.2fs)\n", i+1, r.OK, trunc(string(r.Result), 200), trunc(r.Error, 200), d.Seconds())
	}

	// read-only checks, run in the kernel
	for _, code := range []string{
		"result = [c.label for c in instance.get_root_collection().children]",
		"s = instance.get_sample(1)\ns.name = 'x'\ns.save()",
		"import os\nos.remove('/tmp/x')",
	} {
		t0 := time.Now()
		ok, why, err := rt.ReadOnly(ctx, code)
		if err != nil {
			return err
		}
		fmt.Printf("read-only %-5v reason=%q  (%s) %.2fs\n", ok, why, trunc(strings.ReplaceAll(code, "\n", "; "), 50), time.Since(t0).Seconds())
	}

	// timeout 1: pure Python loop -> KeyboardInterrupt
	t0 := time.Now()
	r, err := rt.Run(ctx, "while True:\n    pass", 3*time.Second)
	if err != nil {
		return err
	}
	fmt.Printf("timeout (while True): ok=%v interrupted=%q restarted=%v after %.2fs; error tail=%q\n", r.OK, r.Interrupted, r.Restarted, time.Since(t0).Seconds(), tail(r.Error, 60))
	rt.T["timeout interrupt"] = time.Since(t0)
	// still logged in, same kernel?
	r, err = rt.Run(ctx, snippet, 60*time.Second)
	if err != nil {
		return err
	}
	fmt.Printf("after interrupt: ok=%v result=%s\n", r.OK, trunc(string(r.Result), 100))

	// timeout 2: ignores SIGINT -> restart, next snippet re-logs in
	t0 = time.Now()
	r, err = rt.Run(ctx, "import signal, time\nsignal.signal(signal.SIGINT, signal.SIG_IGN)\ntime.sleep(600)", 3*time.Second)
	if err != nil {
		return err
	}
	fmt.Printf("timeout (ignores SIGINT): ok=%v restarted=%v after %.2fs; error=%q\n", r.OK, r.Restarted, time.Since(t0).Seconds(), tail(r.Error, 90))
	rt.T["unresponsive->restart"] = time.Since(t0)
	t0 = time.Now()
	r, err = rt.Run(ctx, snippet, 60*time.Second)
	if err != nil {
		return err
	}
	rt.T["first snippet after restart"] = time.Since(t0)
	fmt.Printf("after restart (re-login): ok=%v result=%s (%.2fs)\n", r.OK, trunc(string(r.Result), 100), time.Since(t0).Seconds())

	if apiref {
		t0 = time.Now()
		md, err := rt.APIReference(ctx)
		if err != nil {
			return fmt.Errorf("apiref: %w", err)
		}
		_ = os.WriteFile("CHEMOTION_API.generated.md", []byte(md), 0o644)
		fmt.Printf("apiref: %d bytes, %d lines (%.2fs) -> CHEMOTION_API.generated.md\n", len(md), strings.Count(md, "\n"), time.Since(t0).Seconds())
	}
	timings("main", rt.T)

	if multi {
		return twoKernels(ctx, c, root, tag, eln)
	}
	return nil
}

// twoKernels runs three releases side by side: tag + v401.1.1 with login, v312.1.1 import only.
func twoKernels(ctx context.Context, c *Client, root, tag string, eln ELN) error {
	fmt.Println("--- parallel kernels")
	versions := []struct {
		tag  string
		eln  ELN
		note string
	}{{tag, eln, ""}, {tagOld, eln, "(v401 client against an ELN 4.0.2 server)"}, {tagLegacy, ELN{}, "(import only, no 3.1 server)"}}
	var wg sync.WaitGroup
	lines := make([]string, len(versions))
	allT := make([]Timings, len(versions))
	for i, v := range versions {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rt := NewRuntime(c, fmt.Sprintf("%s/multi%d", jobsFolder, i), root, v.tag, "multi-"+v.tag, v.eln)
			defer rt.Close()
			t0 := time.Now()
			if err := rt.Start(ctx); err != nil {
				lines[i] = fmt.Sprintf("%s: start failed: %v", v.tag, err)
				return
			}
			if _, err := rt.Provision(ctx); err != nil {
				lines[i] = fmt.Sprintf("%s: provision failed: %v", v.tag, err)
				return
			}
			if err := rt.Prepare(ctx); err != nil {
				lines[i] = fmt.Sprintf("%s: prepare failed: %v", v.tag, err)
				return
			}
			extra := ""
			if v.eln.URL != "" {
				r, err := rt.Run(ctx, "import importlib.metadata as m, chemotion_api\nresult = {'dist': m.version('chemotion-api'), 'api_module_version': getattr(chemotion_api, '__version__', None), 'collections': len(instance.get_root_collection().children)}", 60*time.Second)
				if err != nil {
					extra = " run failed: " + err.Error()
				} else {
					extra = fmt.Sprintf(" run ok=%v result=%s err=%q", r.OK, r.Result, trunc(r.Error, 120))
				}
			}
			lines[i] = fmt.Sprintf("%s %s: module=%v dist=%v python=%v libmagic=%v%s (total %.1fs)", v.tag, v.note, rt.Info["module_version"], rt.Info["dist_version"], rt.Info["python"], rt.Info["libmagic"], extra, time.Since(t0).Seconds())
			allT[i] = rt.T
		}()
	}
	wg.Wait()
	for i, l := range lines {
		fmt.Println(" ", l)
		timings(versions[i].tag, allT[i])
	}
	return nil
}

func trunc(s string, n int) string {
	if len(s) > n {
		return s[:n] + "..."
	}
	return s
}

func tail(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) > n {
		return "..." + s[len(s)-n:]
	}
	return s
}
