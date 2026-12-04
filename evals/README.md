# Evals

`run_eval.py` runs every task of a task file with one or more models, each
task `--runs` times, through the headless Go program `chem-assistent-headless`
(the app's agent, tools and system prompt, no window) via the `chemassistent`
wrapper; `--headless-bin PATH` names the program, else `$CHEMASSISTENT_HEADLESS`,
else it is built from this tree with `go build`. Every task needs a JupyterLab
(`--jupyter URL|saved`, required): the agent's snippets and the tasks'
setup/check/cleanup code run in its kernels, logged in to the ELN (the kernel
must run Python 3.14; `chem-assistent jupyter-container start`). Snippets run
automatically, so the tasks need a Chemotion they may write to: by default the local test instance
(chemotionapi's `tests/config.json`, `CHEMOTION_TEST_CONFIG` overrides the
path); `--saved-chemotion` uses the app's saved Chemotion instead.

```sh
.venv/bin/python `evals/run_eval.py --model alias.complex-gpt --runs 3`
.venv/bin/python evals/run_eval.py --model alias.complex-gpt,alias.complex-local --runs 5 --only create-sample
```

The AI endpoint and token come from the saved settings (`--ai-url`,
`KI_TOOLBOX_API_KEY`). Options: `--tasks FILE`, `--only ID`, `--out DIR`,
`--jupyter URL|saved` (required),
`--approve all|readonly|none`, `--timeout S` (per run), `--keep` (no cleanup),
`--with-lessons` (ignored: the headless program reads no lessons), `--no-transcripts`, `--no-chemotion`, `--server-cache`.
Every request carries LiteLLM's `"cache": {"no-cache": true}`: the
KI-Toolbox answers an identical request from its response cache (in 0.1 s,
the same text), so repeated runs would otherwise only repeat the first one.
`--server-cache` leaves the field out (for servers that refuse it). The exit code is 0 only if
every run passed.

Bugs in chemotion_api: the agent runs with the developer mode's
`report_api_bug` and the developer prompt, so a bug it hits during a task
becomes an issue of the chemotionapi repository, created with the settings'
`github_token` (Developer tab) or `GITHUB_TOKEN`; the issue says it came from
an eval run and names the task. An open issue with the same title is not
created twice. Without a token the reports are saved as drafts in
`~/.local/state/chem-assistent/issues/` (with a prefilled GitHub link in the
results). The console prints each report. `--no-report-bugs` switches this off.

## Output

`evals/results/<time>_<models>/` (or `--out`), rewritten after every run, so
an interrupted eval keeps its finished runs:

- `results.json`: `meta` (date, models, runs, task file + hash, approve mode,
  AI URL, Chemotion URL, chemotionapi tag, git commit, system prompt),
  `summary` (per model, overall and per task: runs, passed, success rate,
  pass@n = share of tasks with at least one passing run, pass^n = with every
  run passing, errors, timeouts, wall time and model time mean/median/min/max,
  input/output tokens mean and total, requests, snippets, cost) and `runs`
  (per run: success, reasons, error, timed_out, seconds, `tokens` = totals
  of input/output/cached/reasoning tokens, cost, requests and model seconds,
  `requests` = the same per chat completion, tool calls by name, tool rounds,
  every executed snippet with purpose, code, seconds and outcome, the
  answers, every check, the setup result, the cleanup, `bug_reports` (title
  and outcome of each report_api_bug call) and the transcript).
- `runs.csv`: one row per run with the numbers.
- `summary.md`: the summary table (also printed at the end).

Token counts are what the server reports (`stream_options.include_usage`);
a server that reports none gives `–`.

## Tasks

```json
{
  "collection": "/AIExamples/ChemAssistent evals",
  "tasks": [
    {
      "id": "set-amount",
      "description": "…",
      "setup": "Python; result = {'label': …, 'id': …}",
      "prompt": "Set the amount of '{setup.label}' in {collection} to 250 mg.",
      "attachments": ["assets/file.pdf"],
      "jupyter": false,
      "expect": {
        "answer_contains": ["…"], "answer_not_contains": ["…"], "answer_regex": "…",
        "files": ["*.png"], "tools": ["delegate_task", {"name": "execute_python", "min": 2}],
        "check": "Python; result = True, or a text saying what is wrong"
      },
      "cleanup": "Python",
      "timeout_s": 600
    }
  ]
}
```

- `attachments`: files sent with the first prompt (paths relative to the
  task file), like files the user attaches in the app; `assets/` holds them
  (`assets/make_regio_paper.py` writes `regio-3b.pdf`).
- `prompt`: a text, or a list of texts sent one after the other in one
  conversation (the checks see the last answer). Placeholders: `{run}` (a
  random tag per run, e.g. `ev3f9a2c`; use it in names so runs do not see each
  other's data), `{collection}` (the task collection's path) and
  `{setup.<key>}` (the setup code's `result`).
- `setup`, `expect.check` and `cleanup` run like the agent's snippets
  (in the program's Chemotion kernel, logged-in `instance`) with `run`, `collection_path`,
  `collection` (the task collection, created if missing), `setup` (the setup
  result), `answer` (the last answer), `exchange` (the run's exchange folder
  as a `Path`, None without JupyterLab) and `delete_element(kind, id)` (REST
  delete, kind e.g. `"samples"`) predefined.
- `jupyter: true`: the agent also gets `execute_jupyter` (the headless
  `ChemAssistent(jupyter=True)`: its own notebook and kernel per run, no
  background jobs) in the JupyterLab of `--jupyter`: a URL as Jupyter prints
  it (`http://host:8888/lab?token=…`, or the token in `JUPYTER_TOKEN`), or
  `saved` for the app's. Without `--jupyter` these tasks are skipped. The
  run's exchange folder is kept in `<out>/exchange/<task>_<run tag>/<id>`
  (figures, CSV files, `chemotion_result_<n>.json`); `results.json` names it
  and the notebook. The kernel is shut down after the run. The kernel needs
  RDKit, pandas, NumPy/SciPy and matplotlib for the shipped tasks.
- `expect.files`: glob patterns that must each match a file in the exchange
  folder (`figure_<n>.png` is a figure the agent showed).
- `expect.tools`: tool names the agent must have called (a name, or
  `{"name", "min"}` for at least `min` calls), e.g. `delegate_task` for a task
  meant to be delegated (subagents, G14).
- A run passes if it ended without error or timeout and every check holds.
  Answer checks compare NFKC-normalized (C₈H₁₀N₄O₂ = C8H10N4O2), case-folded
  text; `answer_regex` is a pattern or a list (case-insensitive).
- Cleanup, after the checks: first the task's own `cleanup`, then
  everything that is new in the task collection since the run started
  (samples, reactions, research plans, wellplates) is deleted, the way the
  ELN's "delete selection" does it (`DELETE /api/v1/ui_state`, which also
  removes the material samples of a deleted reaction; ELN 3.1 has no REST
  DELETE for research plans). Elements the agent created elsewhere are not
  found.
