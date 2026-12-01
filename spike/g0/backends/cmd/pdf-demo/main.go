// pdf-demo: text per page and a rendered region of a PDF, with timings and memory.
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"chemassistent-spike/backends/pdf"
)

func rss() string {
	raw, _ := os.ReadFile("/proc/self/status")
	var out []string
	for _, l := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(l, "VmRSS") || strings.HasPrefix(l, "VmHWM") {
			out = append(out, strings.Join(strings.Fields(l), " "))
		}
	}
	return strings.Join(out, ", ")
}

func main() {
	file := flag.String("pdf", "/home/martin/Deveolop/KIT/ChemAssistent/evals/assets/regio-3b.pdf", "PDF")
	region := flag.String("region", "top", "region")
	page := flag.Int("page", 1, "page")
	out := flag.String("out", filepath.Join(os.TempDir(), "pdf-demo"), "output folder")
	cache := flag.String("cache", "", "wazero compilation cache folder (empty: none)")
	flag.Parse()
	fmt.Println("before init:", rss())
	t0 := time.Now()
	e, err := pdf.NewWithCache(*cache)
	must(err)
	defer e.Close()
	fmt.Printf("init (wasm compile + instance): %v; %s\n", time.Since(t0).Round(time.Millisecond), rss())
	t0 = time.Now()
	doc, err := e.Open(*file)
	must(err)
	defer doc.Close()
	fmt.Printf("open: %v, %d page(s)\n", time.Since(t0).Round(time.Microsecond), doc.Pages)
	t0 = time.Now()
	lines, err := doc.Lines()
	must(err)
	fmt.Printf("text: %v, %d lines\n", time.Since(t0).Round(time.Microsecond), len(lines))
	for _, l := range lines {
		fmt.Println("  |", l)
	}
	must(os.MkdirAll(*out, 0o755))
	for i := 0; i < 2; i++ {
		t0 = time.Now()
		img, err := doc.Render(*page, *region)
		must(err)
		fmt.Printf("render page %d region %q #%d: %v -> %dx%d, %d bytes PNG\n", *page, *region, i+1, time.Since(t0).Round(time.Millisecond), img.Width, img.Height, len(img.Data))
		if i == 0 {
			p := filepath.Join(*out, fmt.Sprintf("page%d-%s.png", *page, *region))
			must(os.WriteFile(p, img.Data, 0o644))
			fmt.Println("wrote", p)
		}
	}
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	fmt.Printf("Go heap in use %d MiB, sys %d MiB; %s\n", m.HeapInuse>>20, m.Sys>>20, rss())
}

func must(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}
