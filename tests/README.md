# Tests

`pytest` tests for the Python that is left after the Go cutover: the pip
package `chemassistent` (`headless.py`, `config.py`, `keystore.py`) and
`evals/run_eval.py`. The application itself (agent, tools, kernel runtime,
settings, GTK) is Go and has its Go tests under `go/` (`cd go && go test ./...`).

The AI is simulated: `fake_ai.py` is a scripted OpenAI-compatible endpoint
(streamed SSE chunks, tool calls split across deltas, HTTP errors). The Go
program is simulated by `fake_headless.py`, a scripted stand-in that speaks the
JSON-lines protocol of `chem-assistent-headless`.

Run:

```
.venv/bin/pip install pytest          # once
.venv/bin/python -m pytest tests/
```

(Create the venv with `/usr/bin/python3 -m venv --system-site-packages .venv`
to give `keystore.py` PyGObject; the tests use an in-memory keyring either way.)

## What tests what

- `test_headless.py`: the wrapper against the fake program: configuration
  handoff, approval callbacks, events, cancel, close/GC killing the program's
  process tree, the version warning, and `test_package_imports` (the package's
  own imports in a subprocess with a throwaway home and a planted
  `chemotion_api.py` that must stay unused).
- `test_eval.py`: `evals/run_eval.py` against the fake program: task loading,
  placeholders, checks, usage/summary tables, approval modes, timeouts, a
  crashing program, bug reports, `--jupyter` handling.
- `test_config.py`: `config.py` and the keyring cache (private file mode, env
  overrides, legacy model ids, keyring failures, migration, save lock).
- `test_headless_live.py`: the real program with the wrapper, `fake_ai`, a
  JupyterLab and the Chemotion test instance; gated by `CHEMASSISTENT_JUPYTER=1`
  and `CHEMASSISTENT_ELN=1` (needs `go` to build the program).

## Chemotion test instance

Tests marked `chemotion` need the local docker test instance from chemotionapi's
`test_config` (port 3579) and are auto-skipped when it is down; deselect them with
`pytest -m "not chemotion"`. Its login is read from
`~/Deveolop/KIT/chemotionapi/tests/config.json` (override with
`CHEMOTION_TEST_CONFIG`); credentials are never committed or printed. What a test
writes goes into `AIExamples/ChemAssistent tests` and is deleted again.

Nothing here touches the user's real config or ELN: the keyring is in memory and
config/state directories are `tmp_path` folders.
