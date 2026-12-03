// Command licenses writes License.md for the Windows bundle (port of windows/licenses.py) and fails
// when the license information is incomplete, so a bundle without it is never released.
//
//	licenses -bundle DIR -input DIR -exe a.exe,b.exe -modcache DIR -goroot DIR -app-license FILE [-out FILE]
//
// It checks that
//   - every DLL and exe in the bundle belongs to a pacman package (owners.tsv in -input, written by
//     go/build/windows/build.sh) and every path listed there exists in the bundle (data folders
//     such as share/icons/Adwaita belong to a package too),
//   - every such package has a license field and at least one license text (texts/<package>/ in -input,
//     the files of the package under share/licenses), and is not (A)GPL without a runtime exception,
//   - every Go module the exes were built from (their embedded build info, no go command) has a
//     LICENSE/COPYING/NOTICE file in the module cache,
//   - the Go standard library's LICENSE and the app's own LICENSE exist.
//
// Everything missing is listed before the exit code 1. It starts no program: the build info comes from
// debug/buildinfo.
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

func main() {
	var (
		bundle     = flag.String("bundle", "", "the bundle folder")
		input      = flag.String("input", "", "folder with owners.tsv, packages.tsv and texts/ (written by build.sh)")
		exes       = flag.String("exe", "", "comma separated Go executables of the bundle (paths)")
		modcache   = flag.String("modcache", defaultModCache(), "the Go module cache (go env GOMODCACHE)")
		goroot     = flag.String("goroot", runtime.GOROOT(), "the Go root (go env GOROOT)")
		appLicense = flag.String("app-license", "", "the app's LICENSE file")
		out        = flag.String("out", "", "output file (default <bundle>/License.md)")
	)
	flag.Parse()
	if *bundle == "" || *input == "" || *exes == "" || *appLicense == "" {
		flag.Usage()
		os.Exit(2)
	}
	if *out == "" {
		*out = filepath.Join(*bundle, OutputName)
	}
	in := Inputs{
		Bundle: *bundle, Input: *input, Exes: strings.Split(*exes, ","),
		ModCache: *modcache, GoRoot: *goroot, AppLicense: *appLicense,
	}
	doc, problems := Collect(in)
	if len(problems) > 0 {
		fmt.Fprintf(os.Stderr, "License information is incomplete (%d problems):\n", len(problems))
		for _, p := range problems {
			fmt.Fprintln(os.Stderr, "  -", p)
		}
		os.Exit(1)
	}
	for _, w := range doc.Warnings {
		fmt.Fprintln(os.Stderr, "warning:", w)
	}
	if err := os.WriteFile(*out, []byte(doc.Markdown()), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Printf("%s: %d packages, %d Go modules, %d license texts\n", *out, len(doc.Packages), len(doc.Modules), len(doc.Texts))
}

func defaultModCache() string {
	if v := os.Getenv("GOMODCACHE"); v != "" {
		return v
	}
	gopath := os.Getenv("GOPATH")
	if gopath == "" {
		home, _ := os.UserHomeDir()
		gopath = filepath.Join(home, "go")
	}
	return filepath.Join(gopath, "pkg", "mod")
}
