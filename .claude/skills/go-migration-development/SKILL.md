---
name: go-migration-development
description: ChemAssistent Go-migration workflow — the Opus orchestrator executes dev/go-migration.md (milestones G0–G9) one milestone at a time with at most two Sonnet worker agents in the wt-a/ChemAssistent / wt-b/ChemAssistent worktrees, ports Python modules to Go under go/ with their tests, keeps file formats compatible with the Python app, makes sure no Python runs locally (only in Jupyter kernels), then reviews, merges, gates on go test + pytest and reports. Use for every Go-migration milestone (Gn), port, spike, worker round, review/merge or report; use milestone-development for the Python milestones (Mn).
---

# ChemAssistent Go migration

You are the **orchestrator** (Opus). You design, brief, review, fix merge interactions, commit,
merge and report. Up to two **Sonnet worker agents** implement. The owner (the repo owner) makes
all product, release and security decisions. This skill is the Go counterpart of
`../milestone-development/SKILL.md`; everything there that is not overridden here still applies
(worktree mechanics, secrets, pitfalls).

## Goal and the one hard rule

The app moves to Go (`dev/go-migration.md`). **The user's machine needs no Python
interpreter.** Go code never starts `python`, `python3`, `pip`, a venv or a `.py` file — not as a
fallback, not "if available". Every line of Python (agent snippets, chemotion_api, the runner
preamble, the `ast` read-only check, the API reference generator, job runner) runs in a
**Jupyter kernel**, sent as code strings. Those strings live as real files under
`go/internal/kernel/py/*.py` (lintable, testable) and are included with `//go:embed`.

Dev tooling may still use Python (pytest for the Python app until G9, fixture generators,
`evals/` until G8 decides), never the shipped Go binary.

## Owner rules (binding)

- One milestone at a time: branch `go/gN-<slug>` from the latest `main`; merge back via a GitHub
  PR. Stop after the milestone and report; start the next only on an explicit go-ahead.
- G0 is a spike: its code lives on the branch and in `dev/g0/` reports; what is kept moves into
  `go/` only with the owner's OK. G0 ends with the owner's answers to D1–D6 in
  `dev/go-migration.md` — no G1 before that.
- The main checkout must be clean before a milestone starts; if it has uncommitted changes, ask
  the owner (never stash/discard on your own).
- **Never more than 2 workers at once.** Workers are Sonnet agents (Agent tool,
  `model: "sonnet"`, `subagent_type: "general-purpose"`, `run_in_background: true`). Workers
  never commit.
- Never merge code that fails tests or acceptance criteria. No unrelated changes. Stop on
  blockers. **Do not change the Python app** in a Go milestone (except the shared files below
  and tests that produce compatibility fixtures); Python fixes go through milestone-development.
- Merging into `main` needs the owner's OK. Until G7, `go/` is not in `install.sh`'s
  `APP_FILES` nor in the Windows spec, so it does not reach users; keep it that way until G7.
  Pushing `.py`/`.svg`/`windows/**` changes still triggers the Windows release workflow.
- Commit trailer and PR footer as in the current system attribution rules.
- Report after each milestone: name, ported modules, tests (Go and Python), compatibility
  checks, review findings + fixes, branch/merge status, risks, open owner decisions.

## Roadmap: `../../../dev/go-migration.md`

- Take the first milestone with status `planned` (or the one the owner names). Sharpen vague
  work packages with the owner first. In the branch set the status to `in progress`, at the end
  to `done (#PR)`.
- Owner decisions D1–D6 are binding once answered; record each answer with its date in the
  file. Defaults until answered: GTK 3 via gotk3 (D3), ELN **API token** login only in the Go
  app (D2: chemotion_api's `Instance(url, token=…)`; the kernel never gets a password), file
  formats shared with the Python app (D6).
- Keep `dev/go-port-status.md` (create it in G1): one row per Python module → Go package,
  status (todo / ported / verified), which Python tests were ported, known differences. A
  module is `verified` only when its Python tests have Go equivalents that pass.

## Layout and house style

- Go module in `go/` (`go.mod`: `module github.com/StarmanMartin/ChemAssistent/go`, the
  installed Go version, `toolchain` pinned). One binary `go/cmd/chem-assistent` with
  subcommands (`settings`, `setup-ai`, `mcp-bridge`, `hotkey`, `headless`, `self-test`) instead
  of separate scripts.
- Packages under `go/internal/` mirror the Python modules: `config`, `keystore`, `history`,
  `lessons`, `jobs`, `training`, `issues`, `apiversions`, `documents`, `docklayout`, `agent`,
  `cliagent`, `mcp`, `jupyter`, `kernel` (runtime + embedded `py/`), `eln` (REST client),
  `views` (element_views/types/generic/analyses), `ipc`, `ui` (all gotk3 code). Only `ui` and
  `cmd/` import gotk3; everything else builds and tests with `CGO_ENABLED=0` and no display.
- Port behavior, not syntax: the Python module and its tests are the specification. Keep names
  close (`LooksReadOnly`, `ReleaseFor`) so CLAUDE.md maps across. Same JSON keys, defaults,
  file paths, permissions (0600, atomic writes), lock file (`config.json.lock`), keyring schema
  and attribute, history/training/lessons formats.
- Standard library first. Allowed dependencies (others need the owner's OK, record them in the
  roadmap): gotk3, godbus, wincred, go-pdfium (WebAssembly mode, no cgo), the official MCP
  go-sdk, a websocket library (coder/websocket), fyne systray. No GTK 4.
- Main thread (GTK) never blocks on network, keyring or kernel: goroutines, results back via
  `glib.IdleAdd`. Every network call takes a `context.Context` with a timeout; cancellation
  replaces Python's "close the response".
- Errors are values with user-readable messages (the Python texts are the reference). No
  panics across package boundaries. `gofmt`, `go vet` clean.
- Windows: `runtime.GOOS == "windows"` / build tags instead of `config.WINDOWS`; no AF_UNIX,
  TCP + token as today.

## Environment

- Repo `/home/martin/Deveolop/KIT/ChemAssistent` (GitHub `StarmanMartin/ChemAssistent`);
  `CLAUDE.md` is the architecture spec of the Python app: read the sections of the modules
  being ported before designing.
- Go 1.26 at `/usr/local/go/bin/go`. gotk3 needs `libgtk-3-dev` and
  `libgtksourceview-4-dev` (not installed as of 2026-12-01): ask the owner to run
  `! sudo apt install libgtk-3-dev libgtksourceview-4-dev` before the first GTK work; never
  run sudo yourself. Go caches are shared between worktrees (`~/go`), fine for parallel builds.
- Worktrees as in milestone-development (`../wt-a/ChemAssistent` on `wt/gN-a`,
  `../wt-b/ChemAssistent` on `wt/gN-b`, symlinked `.venv`/`workspace` for the Python tests).
  If they exist on an old detached commit, `git -C ../wt-a/ChemAssistent switch -c wt/gN-a
  go/gN-<slug>` after checking they are clean.
- **Kernel tests** need a JupyterLab that reaches the ELN: a local scratch server
  (`JUPYTER_TEST_BIN`, see CLAUDE.md testing notes) with `pip` available; chemotion_api is
  installed into it by the Go code itself (`pip --target` per tag, the thing under test). The
  docker test instance (ELN 4.0.1, port 3579) is reachable from a local server only. Gate kernel
  and ELN tests behind env vars (`CHEMASSISTENT_JUPYTER`, `CHEMASSISTENT_ELN`) and
  `t.Skip` with the reason when unset or down, like conftest does.
- The Chemotion test login is in `~/Deveolop/KIT/chemotionapi/tests/config.json`; for token
  login the owner creates a token (the ELN needs 2FA) — ask, never print it.
- Design docs and round reports: git-ignored `dev/gN/`.

## A worker round

1. Design first: `dev/gN/design.md` (numbered sections, orchestrator-amendments §0 that
   overrides the rest, Go package APIs as signatures, which Python tests are ported, acceptance
   criteria). Get owner decisions on open choices.
2. Split into disjoint **packages** with explicit file ownership. Good seams: `config`+`keystore`
   / `history`+`lessons`+`training`; `agent` / `jupyter`+`kernel`; `eln` / `views`;
   `ui` window+chat / `ui` dock+explorer+details. Never give both workers `go.mod`/`go.sum`:
   workers list new dependencies in their report, you add them (`go get`) before or between
   rounds.
3. **Orchestrator-owned shared files** — workers list needed edits in their report:
   `CLAUDE.md` (gets a "Go port" section that describes every Go package as it lands; keep the
   Python sections until G9), `README.md`, `go/go.mod`/`go.sum`, `.github/workflows/*`,
   `install.sh`/`install.ps1`, `dev/go-migration.md`, `dev/go-port-status.md`.
4. Brief = the worker's entire context. Include: absolute worktree path ("work only there, never
   touch the main checkout"), "read CLAUDE.md sections X, Y and the Python module + its tests",
   binding design sections by path, exact scope and package ownership, what the other worker
   does, **the hard rule (no Python started from Go)**, "do not commit", "do not change Python
   files", file-format compatibility requirements, tests:
   `cd go && go vet ./internal/<pkg>/... && go test ./internal/<pkg>/...` (no kernel/ELN env
   vars: only you run those), house style above, report file `dev/gN/round<k>-<topic>.md`
   (files, commands, results, Python tests ported / not ported and why, deviations from the
   Python behavior, needed shared-file edits, new dependencies).
5. Launch both workers in one message; you are notified on completion. Never write watcher
   loops.
6. Review each diff yourself:
   - compare with the Python module line by line for behavior: limits, defaults, error texts,
     edge cases its tests cover; every deviation must be in the report and justified;
   - `grep -rnE 'exec\.Command\(|os/exec' go/` — every hit must start something other than
     Python (CLI agents, MCP servers, git is not needed either); any `python`/`pip`/`.py` in an
     exec is a blocker;
   - embedded kernel code under `go/internal/kernel/py/` is plain Python run in the kernel:
     review it like Python app code (it handles credentials: token only, never echoed into
     notebook cells or outputs; the runner preamble is executed `silent`/`store_history=False`);
   - GTK-free packages do not import gotk3 (`go list -deps` check);
   - goroutines that touch GTK go through `glib.IdleAdd`; contexts and timeouts on all I/O;
   - look at screenshots for UI work.
7. Commit in the worktree (`gN round k: <summary>`), merge into the milestone branch
   (`git merge --no-ff wt/gN-b`, then `wt/gN-a`), resolve conflicts. Shared-file, `go.mod` and
   CLAUDE.md updates as a separate commit. Commit with explicit `git add <files>`.
8. Gate, **serially**:
   - `cd go && gofmt -l . | (! grep .) && go vet ./... && go test ./...`;
   - `CGO_ENABLED=0 go test` for every package except `ui` and `cmd` (proves no cgo/GTK leak);
   - the no-Python check of step 6 over the whole `go/` tree;
   - compatibility: files written by the Python app (config, history, lessons, jobs, training,
     dock layout; fixtures made with the Python code, kept in `go/testdata/compat/`) are read by
     Go and written back so the Python tests still accept them; `.venv/bin/python -m pytest
     tests/ -q` stays green;
   - with the env vars set: kernel tests (local JupyterLab) and ELN tests against the test
     instance — check they ran, not skipped; both ELN lines where the milestone touches the ELN
     (v312 needs a 3.1.x server: say so when none is available);
   - GTK changes: run `go run ./cmd/chem-assistent --show` with throwaway config/state dirs
     (env overrides, never the user's real config) and capture the window
     (`gdk.PixbufGetFromWindow`); compare with the Python app on the parity checklist;
   - Windows: only the CI build and `self-test` (`go-release.yml`; it runs by itself only on main and
     `release/**`, so for installer, bundle or Windows-specific changes start it on the milestone branch
     by hand before the merge: `gh workflow run go-release.yml --ref go/gN-<slug>`);
   - agent prompt or tool changes: propose an eval run (costs tokens); the owner decides.

## Finish

Push `go/gN-<slug>`, open the PR (what was ported, Python tests ported, compatibility results,
verification commands and results, screenshots, open decisions), wait for CI, get the owner's
OK, merge, mark the milestone `done (#PR)` and update `dev/go-port-status.md`, remove or reset
the worktrees (`git worktree remove ../wt-a/ChemAssistent`, same for `wt-b`, `wt/gN-*` branches
deleted), report and stop.

## Pitfalls

- All pitfalls of milestone-development apply (zsh quoting, no `pgrep` watchers, WSLg X11,
  Chemotion test data only in `AIExamples/ChemAssistent tests` and deleted afterwards).
- gotk3 builds are slow the first time (minutes, cgo); run `go build ./internal/ui/...` once
  before briefing UI workers so their first test does not time out.
- gotk3 objects must only be touched on the GTK main thread; a race shows up as random crashes,
  run UI checks with `-race` once per milestone.
- go-pdfium's WebAssembly instance is not goroutine-safe: one pool/lock, like `documents._lock`.
- Jupyter kernels outlive the test: every kernel test shuts down its sessions in `t.Cleanup`.
- A kernel that installs chemotion_api with `pip --target` keeps the old module imported:
  switching releases needs a new kernel (the same reason the Python Explorer uses a helper
  process).
- The ELN test instance runs one line at a time; the Go REST client must still be tested
  against both lines' recorded fixtures (`tests/fixtures/elements/`).
