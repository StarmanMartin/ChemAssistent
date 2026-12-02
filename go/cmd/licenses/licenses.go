package main

import (
	"crypto/sha256"
	"debug/buildinfo"
	"encoding/hex"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// OutputName is the file written into the bundle.
const OutputName = "License.md"

// SourceContact sends the source code of the (L)GPL components on request (the written offer).
// Same person as windows/licenses.py.
const SourceContact = "David Herrmann, david.herrmann@kit.edu, Hermann-von-Helmholtz-Platz 1, 76344 Eggenstein-Leopoldshafen, Germany"

// mingwPrefix is stripped from MSYS2 package names for display.
const mingwPrefix = "mingw-w64-ucrt-x86_64-"

// Inputs are the folders and files Collect reads.
type Inputs struct {
	Bundle, Input, ModCache, GoRoot, AppLicense string
	Exes                                        []string
}

// Text is one license text; Source says where it came from.
type Text struct {
	ID     string // short hash, the heading in License.md
	Name   string // file name of the first use
	Body   string
	UsedBy []string
}

// Package is a pacman package whose files are in the bundle.
type Package struct {
	Name, Version, License, URL, Note string
	Files                             []string // bundle-relative paths it owns
	Texts                             []*Text
}

// Module is a Go module (or the standard library) the exes were built from.
type Module struct {
	Path, Version string
	Texts         []*Text
	Note          string
}

// Doc is everything License.md says.
type Doc struct {
	Packages []*Package
	Modules  []*Module
	Texts    []*Text
	AppText  *Text
	Warnings []string
}

// notes: facts that the package metadata does not say (keyed by the package name without prefix).
var notes = map[string]string{
	"librsvg": "librsvg is written in Rust and contains statically linked Rust crates under permissive licenses " +
		"(mostly MIT and/or Apache-2.0); they are listed in Cargo.lock of its source.",
	"freetype":           "Portions of this software are copyright (C) The FreeType Project (www.freetype.org). All rights reserved.",
	"libjpeg-turbo":      "This software is based in part on the work of the Independent JPEG Group.",
	"gcc-libs":           "The GCC runtime libraries (libgcc, libstdc++) are under the GPL with the GCC Runtime Library Exception.",
	"adwaita-icon-theme": "Icon theme data (CC-BY-SA-3.0 or LGPL-3.0), shipped as files, not linked.",
}

// reviewedCopyleft lists packages whose strong-copyleft license (GPL/AGPL without an exception) was
// looked at and accepted: every new one fails the build until the owner decides.
var reviewedCopyleft = map[string]bool{
	// Only its index.theme is shipped (as in the Python bundle); the license is GPL-2.0-only.
	"hicolor-icon-theme": true,
	// libjbig-0.dll, a dependency of libtiff (linked by MSYS2's gdk-pixbuf; the app never uses TIFF or
	// JBIG). GPL-2.0-or-later, combinable with the app's AGPL-3.0; its text and the source offer are
	// in License.md. Accepted by the owner on 2026-12-02 (G7).
	"jbigkit": true,
}

var strongGPL = regexp.MustCompile(`(^|[^A-Za-z])A?GPL`)

// Collect gathers everything and returns the problems found (an empty list means License.md may be written).
func Collect(in Inputs) (*Doc, []string) {
	c := &collector{in: in, texts: map[string]*Text{}}
	c.packages()
	c.modules()
	c.app()
	if len(c.problems) > 0 {
		return nil, c.problems
	}
	doc := &Doc{Packages: c.pkgs, Modules: c.mods, AppText: c.appText, Warnings: c.Warnings}
	for _, t := range c.texts {
		doc.Texts = append(doc.Texts, t)
	}
	sort.Slice(doc.Texts, func(i, j int) bool {
		return doc.Texts[i].Name < doc.Texts[j].Name || (doc.Texts[i].Name == doc.Texts[j].Name && doc.Texts[i].ID < doc.Texts[j].ID)
	})
	return doc, nil
}

type collector struct {
	Warnings []string
	in       Inputs
	problems []string
	texts    map[string]*Text // by id
	pkgs     []*Package
	mods     []*Module
	appText  *Text
}

// onlyStrong: every license named is GPL or AGPL (not LGPL), so there is no weaker alternative.
func onlyStrong(license string) bool {
	n := 0
	for _, tok := range strings.FieldsFunc(license, func(r rune) bool { return r == ' ' || r == '\t' || r == ',' || r == '(' || r == ')' }) {
		switch strings.ToUpper(tok) {
		case "AND", "OR", "WITH":
			continue
		}
		n++
		if !strongGPL.MatchString(tok) {
			return false
		}
	}
	return n > 0
}

func (c *collector) fail(format string, args ...any) {
	c.problems = append(c.problems, fmt.Sprintf(format, args...))
}

// text registers a license text (identical texts are stored once) used by user.
func (c *collector) text(name string, body []byte, user string) *Text {
	norm := strings.TrimRight(strings.ReplaceAll(string(body), "\r\n", "\n"), "\n ")
	sum := sha256.Sum256([]byte(norm))
	id := hex.EncodeToString(sum[:])[:8]
	t := c.texts[id]
	if t == nil {
		t = &Text{ID: id, Name: name, Body: norm}
		c.texts[id] = t
	}
	for _, u := range t.UsedBy {
		if u == user {
			return t
		}
	}
	t.UsedBy = append(t.UsedBy, user)
	return t
}

func readTable(file string) ([][]string, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	var rows [][]string
	for _, line := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
		if strings.TrimSpace(line) == "" || strings.HasPrefix(line, "#") {
			continue
		}
		rows = append(rows, strings.Split(line, "\t"))
	}
	return rows, nil
}

func short(pkg string) string { return strings.TrimPrefix(pkg, mingwPrefix) }

// packages: owners.tsv + packages.tsv + texts/.
func (c *collector) packages() {
	owners, err := readTable(filepath.Join(c.in.Input, "owners.tsv"))
	if err != nil {
		c.fail("owners.tsv: %v", err)
		return
	}
	metas, err := readTable(filepath.Join(c.in.Input, "packages.tsv"))
	if err != nil {
		c.fail("packages.tsv: %v", err)
		return
	}
	byName := map[string]*Package{}
	for _, m := range metas {
		if len(m) < 4 {
			c.fail("packages.tsv: bad line %q", strings.Join(m, "\t"))
			continue
		}
		byName[m[0]] = &Package{Name: m[0], Version: m[1], License: strings.TrimSpace(m[2]), URL: m[3], Note: notes[short(m[0])]}
	}
	owned := map[string]bool{} // bundle-relative path (or folder) -> true
	for _, o := range owners {
		if len(o) < 2 {
			c.fail("owners.tsv: bad line %q", strings.Join(o, "\t"))
			continue
		}
		rel, name := path.Clean(filepath.ToSlash(o[0])), o[1]
		p := byName[name]
		if p == nil {
			c.fail("%s is owned by %s, which packages.tsv does not describe", rel, name)
			continue
		}
		if _, err := os.Stat(filepath.Join(c.in.Bundle, filepath.FromSlash(rel))); err != nil {
			c.fail("owners.tsv lists %s, which is not in the bundle", rel)
			continue
		}
		owned[rel] = true
		p.Files = append(p.Files, rel)
	}
	// every DLL and exe of the bundle has an owner (a data folder owns what is below it)
	ours := map[string]bool{}
	for _, e := range c.in.Exes {
		ours[strings.ToLower(filepath.Base(e))] = true
	}
	_ = filepath.WalkDir(c.in.Bundle, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		low := strings.ToLower(d.Name())
		if !strings.HasSuffix(low, ".dll") && !strings.HasSuffix(low, ".exe") {
			return nil
		}
		rel, _ := filepath.Rel(c.in.Bundle, p)
		rel = filepath.ToSlash(rel)
		if ours[low] && !strings.Contains(rel, "/") {
			return nil
		}
		for dir := rel; dir != "." && dir != "/"; dir = path.Dir(dir) {
			if owned[dir] {
				return nil
			}
		}
		c.fail("%s is in the bundle but belongs to no package (owners.tsv)", rel)
		return nil
	})
	for _, p := range byName {
		if len(p.Files) == 0 {
			continue // described but nothing of it ended up in the bundle
		}
		sort.Strings(p.Files)
		c.checkPackage(p)
		c.pkgs = append(c.pkgs, p)
	}
	sort.Slice(c.pkgs, func(i, j int) bool { return short(c.pkgs[i].Name) < short(c.pkgs[j].Name) })
}

func (c *collector) checkPackage(p *Package) {
	if p.License == "" || strings.EqualFold(p.License, "None") {
		c.fail("package %s has no license field", p.Name)
	} else if strongGPL.MatchString(p.License) && !strings.Contains(strings.ToLower(p.License), "exception") && !reviewedCopyleft[short(p.Name)] {
		if onlyStrong(p.License) {
			c.fail("package %s is %s: GPL/AGPL without an exception needs the owner's review (reviewedCopyleft in go/cmd/licenses)", p.Name, p.License)
		} else {
			// e.g. "LGPL-2.1-or-later GPL-3.0-or-later": the library under the first, its tools under the second.
			c.Warnings = append(c.Warnings, fmt.Sprintf("package %s lists %s: check that the files in the bundle are the permissive/LGPL part", p.Name, p.License))
		}
	}
	dir := filepath.Join(c.in.Input, "texts", p.Name)
	entries, _ := os.ReadDir(dir)
	n := 0
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		body, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil || len(strings.TrimSpace(string(body))) == 0 {
			continue
		}
		p.Texts = append(p.Texts, c.text(strings.ReplaceAll(e.Name(), "__", "/"), body, short(p.Name)))
		n++
	}
	if n == 0 {
		c.fail("package %s (%s) has no license text under share/licenses", p.Name, p.License)
	}
}

var licenseFile = regexp.MustCompile(`(?i)^(licen[cs]e|copying|notice|patents|unlicense)([._-].*)?$`)

// escapeModule is Go's case encoding of module cache folders (upper case letter -> "!" + lower case).
func escapeModule(p string) string {
	var b strings.Builder
	for _, r := range p {
		if r >= 'A' && r <= 'Z' {
			b.WriteByte('!')
			b.WriteRune(r + 'a' - 'A')
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func (c *collector) licenseFiles(dir, user string) []*Text {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var texts []*Text
	for _, e := range entries {
		if e.IsDir() || !licenseFile.MatchString(e.Name()) {
			continue
		}
		body, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil || len(strings.TrimSpace(string(body))) == 0 {
			continue
		}
		texts = append(texts, c.text(e.Name(), body, user))
	}
	return texts
}

// modules: the build info of the exes (union), the standard library, go-pdfium's embedded PDFium.
func (c *collector) modules() {
	type dep struct{ path, version, dir string }
	deps := map[string]dep{}
	goVersion := ""
	for _, exe := range c.in.Exes {
		bi, err := buildinfo.ReadFile(exe)
		if err != nil {
			c.fail("build info of %s: %v", exe, err)
			continue
		}
		goVersion = bi.GoVersion
		for _, d := range bi.Deps {
			m := d
			if d.Replace != nil {
				m = d.Replace
			}
			dir := filepath.Join(c.in.ModCache, escapeModule(m.Path)+"@"+m.Version)
			if m.Version == "" || strings.HasPrefix(m.Path, ".") || filepath.IsAbs(m.Path) {
				c.fail("module %s is replaced by a local directory: no license can be taken from the module cache", d.Path)
				continue
			}
			deps[d.Path] = dep{d.Path, m.Version, dir}
		}
	}
	var names []string
	for p := range deps {
		names = append(names, p)
	}
	sort.Strings(names)
	for _, name := range names {
		d := deps[name]
		m := &Module{Path: d.path, Version: d.version}
		m.Texts = c.licenseFiles(d.dir, "module "+d.path)
		if len(m.Texts) == 0 {
			c.fail("Go module %s %s has no LICENSE/COPYING/NOTICE file in %s", d.path, d.version, d.dir)
		}
		c.mods = append(c.mods, m)
	}
	// the standard library and runtime that every Go program contains
	std := &Module{Path: "Go standard library and runtime", Version: goVersion}
	std.Texts = c.licenseFiles(c.in.GoRoot, "Go standard library")
	if len(std.Texts) == 0 {
		c.fail("no LICENSE in the Go root %s", c.in.GoRoot)
	}
	c.mods = append(c.mods, std)
	// go-pdfium carries PDFium as a WebAssembly blob without a license file of its own
	if d, ok := deps["github.com/klippa-app/go-pdfium"]; ok {
		pd := &Module{Path: "PDFium (WebAssembly build inside go-pdfium)", Version: "from " + d.version,
			Note: "Apache-2.0 (the PDFium project; the libraries built into it - FreeType, libjpeg-turbo, OpenJPEG, " +
				"zlib, lcms2, abseil and others - bring their own permissive licenses, see https://pdfium.googlesource.com/pdfium/+/main/third_party/). " +
				"The Apache-2.0 text follows."}
		if w, ok := deps["github.com/tetratelabs/wazero"]; ok {
			for _, t := range c.licenseFiles(w.dir, "PDFium") {
				if strings.Contains(t.Body, "Apache License") {
					pd.Texts = append(pd.Texts, t)
				}
			}
		}
		if len(pd.Texts) == 0 {
			c.fail("the Apache-2.0 text for PDFium (taken from the wazero module) was not found")
		}
		c.mods = append(c.mods, pd)
	}
}

func (c *collector) app() {
	body, err := os.ReadFile(c.in.AppLicense)
	if err != nil || len(strings.TrimSpace(string(body))) == 0 {
		c.fail("the app's license file %s: %v", c.in.AppLicense, err)
		return
	}
	c.appText = c.text("ChemAssistent LICENSE", body, "ChemAssistent")
}

// Markdown renders License.md.
func (d *Doc) Markdown() string {
	var b strings.Builder
	w := func(format string, args ...any) { fmt.Fprintf(&b, format, args...) }
	w("# Third-party licenses\n\n")
	w("ChemAssistent itself is licensed as in `LICENSE.txt` (license text `%s` below). The program is a Go executable that uses the GTK 3 toolkit\n", d.AppText.ID)
	w("and its libraries as dynamic libraries (DLLs) next to the executables; the files of the libraries are not modified.\n")
	w("Everything below is what this folder actually contains; the build fails when a license text is missing.\n\n")
	w("## Written offer for the source code\n\n")
	w("The libraries marked LGPL or GPL-with-exception below are free software. You may replace the DLLs in this folder by your own\n")
	w("builds of them. The source code of the version in this build is available from the project pages linked in the table, and on request\n")
	w("(for three years from the date of the download) from: %s.\n\n", SourceContact)
	w("## Libraries and data files (MSYS2 UCRT64 packages)\n\n")
	w("| Component | Version | License | Files in this folder | License texts |\n|---|---|---|---|---|\n")
	for _, p := range d.Packages {
		ids := make([]string, len(p.Texts))
		for i, t := range p.Texts {
			ids[i] = "`" + t.ID + "`"
		}
		w("| [%s](%s) | %s | %s | %s | %s |\n", short(p.Name), p.URL, p.Version, esc(p.License), esc(summarize(p.Files)), strings.Join(ids, ", "))
	}
	b.WriteString("\n")
	for _, p := range d.Packages {
		if p.Note != "" {
			w("- **%s**: %s\n", short(p.Name), p.Note)
		}
	}
	w("\n## Go modules and runtime in the executables\n\n| Module | Version | License texts |\n|---|---|---|\n")
	for _, m := range d.Modules {
		ids := make([]string, len(m.Texts))
		for i, t := range m.Texts {
			ids[i] = "`" + t.ID + "`"
		}
		w("| %s | %s | %s |\n", m.Path, m.Version, strings.Join(ids, ", "))
	}
	b.WriteString("\n")
	for _, m := range d.Modules {
		if m.Note != "" {
			w("- **%s**: %s\n", m.Path, m.Note)
		}
	}
	w("\n## License texts\n")
	for _, t := range d.Texts {
		w("\n### `%s` - %s\n\nUsed by: %s\n\n```text\n%s\n```\n", t.ID, t.Name, strings.Join(t.UsedBy, ", "), t.Body)
	}
	return b.String()
}

func esc(s string) string { return strings.ReplaceAll(s, "|", `\|`) }

func summarize(files []string) string {
	if len(files) <= 3 {
		return strings.Join(files, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(files[:2], ", "), len(files)-2)
}
