# Evals

## Chemotion workflow benchmark

[run_chemotion_eval.py](run_chemotion_eval.py) runs 56 synthetic ELN tasks against KIT KI-Toolbox's
`alias.medium-local` and `alias.simple-local`. The catalog covers 12 collection tasks, 12 sample
tasks, 11 reaction tasks, 10 research plan tasks and 11 analysis data tasks. It includes nested
collection creation and moves, record creation and edits, research plan tables, dataset metadata,
and calculations from CSV attachments stored in Chemotion.

```sh
# Inspect the catalog offline.
python3 evals/run_chemotion_eval.py --list

# Test both models on one write and one analysis task.
python3 evals/run_chemotion_eval.py --only collection-rename --only analysis-chromatogram-peak

# Run all 56 tasks with both models (112 attempts).
python3 evals/run_chemotion_eval.py
```

The default headless backend uses the app's saved JupyterLab for Chemotion code. Set `--jupyter URL`
and `JUPYTER_TOKEN` to select another kernel server. Give the KIT token through the app settings or
`KI_TOOLBOX_API_KEY`. The runner builds the headless program with Go unless you set
`--headless-bin` or `CHEMASSISTENT_HEADLESS`. It reads the local test ELN login from
`CHEMOTION_TEST_CONFIG` or the sibling `chemotionapi/tests/config.json`. Use `--saved-chemotion`
when the app is configured for a dedicated test ELN and user. This suite writes to that ELN.
Each attempt gets a separate top-level evaluation collection and a fresh conversation. The runner
cleans up known test records and empty collections after verification. Unexpected records are
preserved for review and reported with the collection path. `--keep` retains all fixtures.
Use `--runs 3` for repeated trials and `--model alias.medium-local` to run a single model.

### OpenCode with the configured Chemotion MCP

```sh
# Discover supported tasks without modifying the ELN or calling a model.
python3 evals/run_chemotion_eval.py --probe-mcp

# Run supported tasks against a native Chemotion MCP configured for your test ELN.
python3 evals/run_chemotion_eval.py --backend opencode
```

OpenCode mode was tested with OpenCode v2. It reads the enabled remote `chemotion` MCP and the `ki-toolbox` provider from
`~/.config/opencode/opencode.json`. Use `--opencode-config`, `--mcp`, or
`--opencode-provider` for different names or locations. It uses the two provider mappings
that send the requested KIT aliases. If the provider references `KI_TOOLBOX_API_KEY`, export it
before running. When the MCP URL ends in `/api/v1/mcp`, the verifier uses that same ELN. If the
configured Bearer token is limited to MCP, set `CHEMOTION_EVAL_API_TOKEN` to a REST API token
for the same ELN account. The model still uses the configured MCP token and its approval policy.
For a separate MCP adapter, use `--saved-chemotion` when the saved ELN matches the adapter's
target. Before the first model call, the MCP must see the fixture collection with the
same ID as the verifier. The OpenCode process runs in an empty working directory with an MCP
tool allowlist. The deterministic verifier still uses the ChemAssistant JupyterLab connection.

The MCP's live tool list determines which tasks can run. Editions that expose reads plus
`create_collection` and `create_sample` can run those workflows. Tasks that require extra tools
for editing, moving, reaction and plan creation, or reading dataset files are recorded as
`unsupported` when the required tools are absent. They are excluded from the quality comparison.
Use the headless backend for all 56 workflows.

When Chemotion holds a requested write for approval, the report includes its action ID and
marks the attempt `pending_approval`. The test collection stays available for the proposed
write. Pending attempts are excluded from graded results.

### Chemotion tool mode

`--tools auto|skill|mcp` (default `auto`; headless backend) is passed to
`new_conversation(chemotion_tools=…)`: `skill` = the agent writes Python with the chemotion_api skill
only, `mcp` = it gets chemotion_api's MCP tools as `chemotion_<tool>` functions (an error when the
installed release has no tool catalog), `auto` = `mcp` when the release has the catalog. Each record
holds `tool_mode` (what the conversation really used) and `chemotion_tool_calls` (the names of its
`chemotion_*` calls); `summary.md` has a "Tools" column (mode and median number of such calls),
`results.json` meta has `tools`, and the output folder is `chemotion-headless-<mode>-…`.
Run the same tasks with `--tools skill` and `--tools mcp` to compare.

### Measurements

Reports are written under `evals/results/chemotion-<backend>-…` after each attempt. Use
`--out PATH` for a new output directory.

- `summary.md` compares strict pass rate, mean task quality, median agent latency, token totals,
  costs and measurement coverage by model and category.
- `runs.csv` records setup, agent and total wall time. It also records summed model request time
  when the backend exposes it, input and output tokens, cost and per-attempt status. OpenCode
  reports agent wall time through the runner. Its JSON stream leaves model-only time blank.
- `results.json` includes the checks, their evidence, per-request telemetry, transcripts and
  cleanup status. Use `--no-transcripts` to omit event and message histories.
- Where the input tokens go: the headless program gives every request the character counts of its
  parts (`context`: system prompt, tool definitions, user, assistant, tool results; images as a
  count). Per attempt `results.json` has `context` (characters summed over the requests),
  `context_tokens` (estimate: each request's `input_tokens` split by the share of each part's
  characters, summed) and `system_tools_tokens_first` (the fixed system+tools overhead of the first
  request). `summary.md` shows the medians per model in "Where input tokens go (estimated)", and
  `runs.csv` the estimated tokens in `ctx_system` … `ctx_tool_results`. The split is an estimate
  (one tokenizer rate for all parts). OpenCode runs and older programs report no `context`; the
  table and columns are then empty or omitted.
- G20 columns (`summary.md` and `--compare`, with the change against each compared folder in
  points; "—" for result folders that lack the data): "Code fallback" = `execute_python` calls /
  (`execute_python` + `chemotion_` tool calls), summed over the attempts' `tool_calls`; "Cached share"
  = sum of `cached_tokens` / sum of `input_tokens` (attempts with usage); "Scope violations" = the
  number of attempts with a scope violation.
- Scope check: after seeding, the fixture kernel lists the whole collection tree (`tree`: path and id
  of every own collection, no elements); after the agent it does so again. The task collection must
  still have its id at its path, and outside its subtree no collection may be created, deleted, moved
  or renamed. Differences go into the record's `scope_violation` (list of texts; `runs.csv` column,
  "Scope violations" section of `summary.md`) and the attempt is `fail` whatever its other checks say
  (error statuses stay, the list is still recorded). Cleanup finds a moved or renamed task collection
  by its id. Parallel runs that create collections elsewhere at the same time would show up as
  violations.

Quality is the fraction of task criteria met. A strict pass also requires checks such as keeping
the identity of renamed or moved records and leaving unrelated fixtures intact. Read tasks check
the returned answer. Write tasks reload the ELN, and dataset-preservation checks compare file
hashes. Unsupported tasks and setup or verifier errors are reported outside the graded attempts.
Agent errors and timeouts receive zero quality. Use a dedicated test account because both
backends can write to the ELN under that account's permissions.

Costs are reported from available provider or OpenCode telemetry. An OpenCode zero may mean that
the model has no configured price and is treated as unknown. Missing cost is estimated from
per-million-token rates: by default [pricing-kit-local.json](pricing-kit-local.json), where the KIT
local aliases `alias.medium-local` and `alias.simple-local` cost 0 (owner decision T42; the
summary then shows an estimated cost of `0`, not `—`). `--pricing path/to/rates.json` replaces it
with your own verified rates, `--no-pricing` leaves the cost unavailable. The file schema is
`{"currency":"EUR","models":{"alias.medium-local":{"input_per_million":0,"output_per_million":0}}}`
(an extra `note` key is ignored). Estimates
use one input rate for all input tokens, including cached tokens. Reported costs and estimates
have separate totals in the summary.

## General-purpose headless evals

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
