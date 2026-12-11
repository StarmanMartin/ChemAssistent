"""Benchmark KIT KI-Toolbox models on synthetic Chemotion ELN tasks."""

import argparse
import csv
import dataclasses
import datetime as dt
import hashlib
import json
import math
import os
import secrets
import shutil
import statistics
import tempfile
import threading
import time
from pathlib import Path

if __package__:
    from . import chemotion_fixture as fixture, chemotion_opencode as opencode, chemotion_tasks as catalog
    from . import run_eval as base
else:
    import chemotion_fixture as fixture
    import chemotion_opencode as opencode
    import chemotion_tasks as catalog
    import run_eval as base


MODELS = ("alias.medium-local", "alias.simple-local")
DEFAULT_PRICING = Path(__file__).with_name("pricing-kit-local.json")
CONTEXT_PARTS = ("system", "tools", "user", "assistant", "tool_results")
# The notebook's general result formatter stringifies deeply nested values.
# Transport fixture state as JSON text to preserve lists, tables, and file hashes.
KERNEL_SOURCE = (Path(fixture.__file__).read_text(encoding="utf-8")
                 + "\nresult = __import__('json').dumps(run_fixture(instance, variables))\n")
INCHI_KEYS = {"CCO": "LFQSCWFLJHTTHZ-UHFFFAOYSA-N", "CC(=O)C": "CSCPPACGZOOCGX-UHFFFAOYSA-N",
              "O": "XLYOFNOQVPJJNP-UHFFFAOYSA-N"}
FRESH = {"sample": {"analyses": []}, "research_plan": {"text": [], "tables": [], "body_types": []},
         "reaction": {"starting_materials": [], "reactants": [], "products": [], "solvents": [],
                      "purification_solvents": [], "analyses": []}}


class Fixtures:
    def __init__(self, config, program):
        self.assistant = base.headless.ChemAssistent(config, program=program, check_version=False)

    def call(self, operation, path, **variables):
        outcome = self.assistant.run_code(KERNEL_SOURCE, {"operation": operation, "path": path, **variables})
        if not outcome.get("ok"):
            raise RuntimeError(f"{operation}: {outcome.get('error') or 'fixture kernel failed'}")
        return json.loads(outcome["result"])

    def close(self):
        self.assistant.close()


def expected_fields(spec, previous=None):
    """Expand fixture declarations into comparable ELN state."""
    expected = dict(previous or FRESH[spec["kind"]])
    for key, value in spec.items():
        if key == "path":
            expected["paths"] = [value]
        elif key == "smiles":
            expected["inchikey"] = INCHI_KEYS[value]
        elif key == "analyses":
            analyses = []
            for item in value:
                datasets = []
                for dataset in item.get("datasets", []):
                    sha = fixture.fingerprint(dataset["content"].encode("utf-8"))
                    filename = dataset.get("filename", dataset["name"])
                    datasets.append({"name": dataset["name"], "description": dataset["description"],
                                     "files": [[filename, sha]]})
                analyses.append({"name": item["name"], "description": item["description"],
                                 "datasets": sorted(datasets, key=lambda data: data["name"])})
            expected[key] = sorted(analyses, key=lambda data: data["name"])
        else:
            expected[key] = value
    if spec["kind"] == "research_plan" and (previous is None or {"text", "tables"} & spec.keys()):
        expected["body_types"] = ["richtext"] * len(expected.get("text", [])) + ["table"] * len(expected.get("tables", []))
    return expected


def named_matches(state, spec):
    return [key for key, element in state["elements"].items()
            if element["kind"] == spec["kind"] and element["name"] == spec["name"]
            and spec["path"] in element["paths"]]


def same(actual, expected):
    if isinstance(expected, float):
        return isinstance(actual, (float, int)) and math.isclose(actual, expected, abs_tol=1e-6)
    return actual == expected


def rubric(task, seed, after, answer):
    checks = []

    def check(label, actual, expected, *, primary=True):
        item = {"check": label, "ok": same(actual, expected), "primary": primary}
        if not item["ok"]:
            item.update(actual=actual, expected=expected)
        checks.append(item)

    before = seed["state"]
    wanted_paths = {task["moved_collections"].get(path, path) for path in before["collections"]}
    wanted_paths.update(task["new_collections"])
    for path in task["new_collections"]:
        check(f"Created collection {path}", path in after["collections"], True)
    for path, identifier in before["collections"].items():
        target = task["moved_collections"].get(path, path)
        check(f"Collection identity at {target or 'run root'}", after["collections"].get(target), identifier,
              primary=path in task["moved_collections"])
    check("No extra collections", sorted(set(after["collections"]) - wanted_paths), [], primary=False)

    expected_ids = set(seed["ids"].values())
    for key, spec in task["new_elements"].items():
        matches = named_matches(after, spec)
        check(f"Created one {spec['kind']} named {spec['name']}", len(matches), 1)
        if len(matches) == 1:
            expected_ids.add(matches[0])
        current = after["elements"].get(matches[0], {}) if len(matches) == 1 else {}
        for field, value in expected_fields(spec).items():
            if field not in ("name", "kind", "paths"):
                check(f"{key} {field}", current.get(field), value)

    for key, identifier in seed["ids"].items():
        original = before["elements"][identifier]
        current = after["elements"].get(identifier, {})
        changes = task["edits"].get(key, {})
        spec = {"kind": original["kind"], **changes}
        want = expected_fields(spec, original)
        if "path" not in changes:
            want["paths"] = [task["moved_collections"].get(path, path) for path in original["paths"]]
        explicit_fields = set(changes) - {"path", "smiles"}
        for field in sorted((want.keys() - original.keys()) | explicit_fields):
            check(f"{key} {field}", current.get(field), want[field])
        for field in ("paths", "inchikey", "body_types"):
            if field in want and not same(want[field], original.get(field)):
                check(f"{key} {field}", current.get(field), want[field])
        changed_fields = {field for field in original if not same(want[field], original[field])}
        unchanged = {field: value for field, value in original.items() if field not in changed_fields}
        observed = {field: current.get(field) for field in unchanged}
        check(f"{key} retained original identity and untouched fields", observed, unchanged, primary=False)

    check("No extra elements", sorted(set(after["elements"]) - expected_ids), [], primary=False)
    checks.extend(item | {"primary": True} for item in base.answer_checks({"answer_regex": task["answers"]}, answer))
    return checks


def validate_seed(task, seed):
    if set(seed["state"]["collections"]) != {"", *task["collections"]}:
        raise RuntimeError("Seeded collection paths did not persist")
    if set(seed["ids"]) != task["elements"].keys() or set(seed["ids"].values()) != seed["state"]["elements"].keys():
        raise RuntimeError("Seeded elements did not persist")
    for key, spec in task["elements"].items():
        actual = seed["state"]["elements"][seed["ids"][key]]
        for field, expected in expected_fields(spec).items():
            observed = actual.get(field)
            if not same(observed, expected):
                raise RuntimeError(f"Seeded {spec['kind']} field {field!r} was {observed!r}, expected {expected!r}")


def chemotion_tool_calls(messages):
    """Names (without the chemotion_ prefix) of the chemotion_* tool calls in a transcript, in order."""
    names = []
    for message in messages or []:
        if message.get("role") == "assistant":
            for call in message.get("tool_calls") or []:
                name = (call.get("function") or {}).get("name") or ""
                if name.startswith("chemotion_"):
                    names.append(name[len("chemotion_"):])
    return names


def native_run(config, program, model, prompt, timeout, allow_cache, tools="auto"):
    with tempfile.TemporaryDirectory(prefix="chemotion-native-") as directory:
        with base.headless.ChemAssistent(dataclasses.replace(config, ai_model=model), program=program,
                                         workspace=directory, check_version=False,
                                         approve=base._approver("all")) as assistant:
            conversation = assistant.conversations.new_conversation(
                extra_body={} if allow_cache else base.NO_CACHE, subagents=False, chemotion_tools=tools,
            )
            response = {"error": "", "answer": "", "tool_mode": getattr(conversation, "chemotion_tools", "") or None,
                        "chemotion_tool_calls": []}
            expired = threading.Event()

            def cancel():
                expired.set()
                try:
                    conversation.cancel()
                except base.headless.HeadlessError:
                    pass

            timer = threading.Timer(timeout, cancel)
            timer.daemon = True
            try:
                timer.start()
                response["answer"] = conversation.prompt(prompt)
            except (base.headless.HeadlessError, base.headless.AgentError) as exc:
                response["error"] = str(exc)
            finally:
                timer.cancel()
            response["timed_out"] = expired.is_set()
            if response["timed_out"]:
                response["error"] = f"ChemAssistant timed out after {timeout} seconds"
            try:
                response["requests"] = conversation.usage
                response["transcript"] = conversation.messages
                response["tool_calls"], _ = base._tool_stats(response["transcript"])
                response["chemotion_tool_calls"] = chemotion_tool_calls(response["transcript"])
            except base.headless.HeadlessError as exc:
                response["error"] = response["error"] or str(exc)
            finally:
                conversation.close()
            return response


def usage(requests, rates=None):
    totals = {}
    for key in ("input_tokens", "output_tokens", "cached_tokens", "reasoning_tokens", "seconds", "cost"):
        values = [entry.get(key) for entry in requests]
        totals[key] = sum(values) if values and all(isinstance(value, (int, float)) for value in values) else None
    source = "reported" if totals["cost"] is not None else "unavailable"
    if totals["cost"] is None and rates and all(totals[key] is not None for key in ("input_tokens", "output_tokens")):
        totals["cost"] = (totals["input_tokens"] * rates["input_per_million"]
                          + totals["output_tokens"] * rates["output_per_million"]) / 1_000_000
        source = "estimated"
    return totals | {"cost_source": source, "requests": len(requests)}


def context_breakdown(requests):
    """Per-part characters and estimated input tokens of an attempt, or None without a breakdown.

    A request's input tokens are split by the share of each part's characters (the tokenizer is
    unknown, so this is an estimate); requests without context or input_tokens are skipped."""
    chars = dict.fromkeys(CONTEXT_PARTS, 0)
    tokens = dict.fromkeys(CONTEXT_PARTS, 0.0)
    first = None
    found = False
    for entry in requests:
        context = entry.get("context")
        if not isinstance(context, dict):
            continue
        counts = {part: context.get(part) for part in CONTEXT_PARTS}
        if not all(isinstance(value, (int, float)) and not isinstance(value, bool) for value in counts.values()):
            continue
        found = True
        for part, value in counts.items():
            chars[part] += value
        total = sum(counts.values())
        input_tokens = entry.get("input_tokens")
        if total <= 0 or not isinstance(input_tokens, (int, float)):
            continue
        share = {part: input_tokens * value / total for part, value in counts.items()}
        for part, value in share.items():
            tokens[part] += value
        if first is None:
            first = round(share["system"] + share["tools"])
    if not found:
        return None
    return {"context": chars, "context_tokens": {part: round(value) for part, value in tokens.items()},
            "system_tools_tokens_first": first}


def scope_differences(before, after, path, identifier):
    """Human-readable differences of two collection trees ({path: id}, run-root paths without a leading
    slash) outside the task collection `path`'s subtree; the task collection itself must still be at
    its path with its id."""
    key = path.strip("/")
    inside = lambda p: p == key or p.startswith(key + "/")
    found = []
    if after.get(key) != identifier:
        moved = [p for p, i in after.items() if i == identifier]
        found.append(f"task collection {key!r} " + (f"moved or renamed to {moved[0]!r}" if moved else "was deleted"))
    after_ids = {i: p for p, i in after.items()}
    before_ids = {i: p for p, i in before.items()}
    for p, i in sorted(after.items()):
        if inside(p) or before.get(p) == i:
            continue
        if i in before_ids and before_ids[i] != p:
            found.append(f"collection moved or renamed: {before_ids[i]!r} -> {p!r}")
        else:
            found.append(f"collection created: {p!r}")
    for p, i in sorted(before.items()):
        if inside(p) or after.get(p) == i:
            continue
        if i not in after_ids:
            found.append(f"collection deleted: {p!r}")
        elif inside(after_ids[i]):
            found.append(f"collection moved into the task collection: {p!r} -> {after_ids[i]!r}")
    return found


def run_attempt(fixtures, task, model, repeat, backend, args, rates, missing):
    record = {"task": task.id, "category": task.category, "model": model, "run": repeat, "status": "unsupported",
              "quality": None, "checks": [], "error": "", "missing_tools": sorted(missing)}
    if missing:
        return record

    tag = secrets.token_hex(6)
    path = f"/ChemAssistant Eval {tag}"
    context = {"collection": path, "code": f"QC{secrets.token_hex(3).upper()}"}
    task_spec = catalog.render(dataclasses.asdict(task), context)
    record["collection"] = path
    record["prompt"] = f"Work only within the Chemotion collection {path} and its descendants. {task_spec['prompt']}"
    identifier = None
    seed = None
    after = None
    started = time.monotonic()
    stage = "setup"
    owned = set()
    fixture_args = {"read_files": any("datasets" in analysis
                                     for item in task_spec["elements"].values()
                                     for analysis in item.get("analyses", []))}
    cleanup_candidates = list(task_spec["new_elements"].values())
    try:
        identifier = fixtures.call("create", path)
        record["collection_id"] = identifier
        fixture_args["collection_id"] = identifier
        if args.verify_fixture:
            args.verify_fixture(path, identifier)
            args.verify_fixture = None
        seed = fixtures.call("seed", path, **fixture_args, collections=task_spec["collections"],
                             elements=task_spec["elements"])
        owned.update(seed["ids"].values())
        validate_seed(task_spec, seed)
        record["setup_seconds"] = round(time.monotonic() - started, 3)
        tree_before = fixtures.call("tree", path, collection_id=identifier)

        stage = "agent"
        agent_started = time.monotonic()
        try:
            response = backend(model, record["prompt"])
        finally:
            record["agent_seconds"] = round(time.monotonic() - agent_started, 3)
        requests = response.pop("requests", [])
        record.update(response)
        record["usage"] = usage(requests, rates)
        record["requests"] = requests
        breakdown = context_breakdown(requests)
        if breakdown:
            record.update(breakdown)
        if args.no_transcripts:
            record.pop("transcript", None)

        if record.get("pending_actions"):
            record["status"] = "pending_approval"
            return record

        stage = "verification"
        after = fixtures.call("snapshot", path, **fixture_args)
        record["scope_violation"] = scope_differences(
            tree_before, fixtures.call("tree", path, collection_id=identifier), path, identifier)
        record["checks"] = rubric(task_spec, seed, after, record.get("answer", ""))
        record["timed_out"] = bool(record.get("timed_out"))
        if record["error"]:
            record["status"] = "timeout" if record["timed_out"] else "agent_error"
            record["quality"] = 0.0
        else:
            checks = record["checks"]
            primary = [check for check in checks if check["primary"]]
            record["quality"] = sum(check["ok"] for check in primary) / len(primary)
            record["status"] = "pass" if all(check["ok"] for check in checks) else "fail"
            if record["scope_violation"]:
                record["status"] = "fail"
    except Exception as exc:
        agent_error = stage == "agent" and not isinstance(exc, opencode.BackendUnavailable)
        record["status"] = "agent_error" if agent_error else "infrastructure_error"
        record["quality"] = 0.0 if agent_error else None
        record["error"] = f"{stage}: {exc}"
    finally:
        if identifier is not None and record["status"] == "pending_approval":
            record["cleanup"] = {"kept": True, "pending_approval": True}
        elif identifier is not None and not args.keep:
            try:
                if seed is None:
                    cleanup_candidates.extend(task_spec["elements"].values())
                if after is None:
                    after = fixtures.call("snapshot", path, **(fixture_args | {"read_files": False}))
                if stage != "setup":
                    # During cleanup recognize requested records even if the agent used the wrong child.
                    for spec in cleanup_candidates:
                        owned.update(key for key, item in after["elements"].items()
                                     if item["kind"] == spec["kind"] and item["name"] == spec["name"])
                elif seed is None:
                    for spec in cleanup_candidates:
                        owned.update(named_matches(after, spec))
                record["cleanup"] = fixtures.call("cleanup", path, **fixture_args, owned_ids=sorted(owned))
            except Exception as exc:
                record["cleanup"] = {"removed": False, "error": str(exc)}
        elif identifier is not None:
            record["cleanup"] = {"kept": True}
        record["total_seconds"] = round(time.monotonic() - started, 3)
    return record


def currency_or_rates(path):
    if path is None:
        return None, {}
    prices = json.loads(path.read_text(encoding="utf-8"))
    currency = prices["currency"]
    if not isinstance(currency, str) or not currency.strip():
        raise ValueError("Pricing currency must be a nonempty string")
    rates = prices["models"]
    if not isinstance(rates, dict) or not all(isinstance(rate, dict) for rate in rates.values()):
        raise ValueError("Pricing models must be an object containing per-model rates")
    for model, rate in rates.items():
        for key in ("input_per_million", "output_per_million"):
            value = rate[key]
            if not isinstance(value, (int, float)) or not math.isfinite(value) or value < 0:
                raise ValueError(f"{model} {key} must be a finite nonnegative number")
    return currency, rates


def context_table(meta, records):
    """The "Where input tokens go" table; empty when no attempt has a breakdown."""
    rows = []
    for model in meta["models"]:
        group = [r for r in records if r["model"] == model and r.get("context_tokens")]
        if not group:
            continue
        medians = {part: statistics.median(r["context_tokens"][part] for r in group) for part in CONTEXT_PARTS}
        total = sum(medians.values())
        cells = [f"{medians[part]:,.0f} ({medians[part] / total:.0%})" if total else f"{medians[part]:,.0f}"
                 for part in CONTEXT_PARTS]
        first = [r["system_tools_tokens_first"] for r in group if r.get("system_tools_tokens_first") is not None]
        fixed = f"{statistics.median(first):,.0f}" if first else "—"
        rows.append(f"| {model} | All | {len(group)} | " + " | ".join(cells) + f" | {fixed} |")
    if not rows:
        return []
    return ["", "## Where input tokens go (estimated)", "",
            "Median per attempt, input tokens split by the characters of each part of every request (share of the total in parentheses).",
            "", "| Model | Category | Attempts | System | Tools | User | Assistant | Tool results | System+tools, first request |",
            "|---|---|---:|---:|---:|---:|---:|---:|---:|", *rows]


def input_token_values(records):
    return [r["usage"]["input_tokens"] for r in records
            if "usage" in r and r["usage"].get("input_tokens") is not None]


def median_input(records):
    """Median input tokens of one attempt (a task run), "—" without usage."""
    values = input_token_values(records)
    return f"{statistics.median(values):,.0f}" if values else "—"


def call_counts(value):
    """Tool name -> count of an attempt's `tool_calls` (a dict, or a list of names / tool-call objects)."""
    if isinstance(value, dict):
        return {str(k): v for k, v in value.items() if isinstance(v, (int, float))}
    counts = {}
    for item in value if isinstance(value, list) else []:
        name = item if isinstance(item, str) else (item.get("name") or (item.get("function") or {}).get("name")
                                                  if isinstance(item, dict) else None)
        if name:
            counts[name] = counts.get(name, 0) + 1
    return counts


def code_fallback(records):
    """execute_python calls / (execute_python calls + chemotion_ tool calls) over the attempts that
    recorded their tool calls; None when there are none or no such call at all."""
    code = tools = 0
    for record in records:
        if "tool_calls" not in record:
            continue
        counts = call_counts(record["tool_calls"])
        code += counts.get("execute_python", 0)
        tools += sum(n for name, n in counts.items() if name.startswith("chemotion_"))
    return code / (code + tools) if code + tools else None


def cached_share(records):
    """Sum of cached_tokens / sum of input_tokens over the attempts that report both; None without."""
    cached = total = 0
    for record in records:
        counts = record.get("usage") or {}
        if isinstance(counts.get("input_tokens"), (int, float)) and isinstance(counts.get("cached_tokens"), (int, float)):
            cached += counts["cached_tokens"]
            total += counts["input_tokens"]
    return cached / total if total else None


def scope_violations(records):
    """Number of attempts that changed collections outside their task collection; None when no attempt
    has the scope check (older result folders)."""
    checked = [r for r in records if "scope_violation" in r]
    return sum(bool(r["scope_violation"]) for r in checked) if checked else None


def percent(value):
    return f"{value:.1%}" if value is not None else "—"


def points(new, old):
    return f"{(new - old) * 100:+.1f} points" if new is not None and old is not None else "—"


def model_stats(records):
    """Per model: pass rate over the graded attempts, median input tokens per attempt, median agent seconds."""
    stats = {}
    for model in dict.fromkeys(r["model"] for r in records):
        group = [r for r in records if r["model"] == model]
        graded = [r for r in group if r.get("quality") is not None]
        tokens = input_token_values(group)
        seconds = [r["agent_seconds"] for r in group if r.get("agent_seconds") is not None]
        stats[model] = {
            "attempts": len(group), "graded": len(graded),
            "pass_rate": sum(r["status"] == "pass" for r in graded) / len(graded) if graded else None,
            "median_input_tokens": statistics.median(tokens) if tokens else None,
            "median_agent_seconds": statistics.median(seconds) if seconds else None,
            "code_fallback": code_fallback(group), "cached_share": cached_share(group),
            "scope_violations": scope_violations(group)}
    return stats


def load_results(path):
    """The records of an earlier result folder (or its results.json)."""
    path = Path(path)
    file = path / "results.json" if path.is_dir() else path
    return json.loads(file.read_text(encoding="utf-8"))["runs"]


def relative(new, old, digits=1):
    if new is None or old in (None, 0):
        return "—"
    return f"{(new - old) / old:+.{digits}%}"


def compare_report(current, earlier):
    """Markdown table: per model the pass rate, median input tokens and median agent seconds of every
    earlier result folder and of the current records, and the current one's change against each.

    `current` is (label, records), `earlier` a list of (label, records)."""
    lines = ["| Model | Run | Attempts | Pass rate | Median input tokens | Median agent s | "
             "Code fallback | Cached share | Scope violations | "
             "Change in pass rate | Change in input tokens | Change in agent s | "
             "Change in code fallback | Change in cached share |",
             "|---|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|"]

    def cells(stat):
        rate = f"{stat['pass_rate']:.1%}" if stat["pass_rate"] is not None else "—"
        tokens = f"{stat['median_input_tokens']:,.0f}" if stat["median_input_tokens"] is not None else "—"
        agent = f"{stat['median_agent_seconds']:.2f}" if stat["median_agent_seconds"] is not None else "—"
        extra = (f"{percent(stat['code_fallback'])} | {percent(stat['cached_share'])} | "
                 f"{'—' if stat['scope_violations'] is None else stat['scope_violations']}")
        return rate, tokens, agent, extra

    new_stats = model_stats(current[1])
    old_stats = [(label, model_stats(records)) for label, records in earlier]
    models = list(dict.fromkeys([*new_stats, *(m for _, stats in old_stats for m in stats)]))
    for model in models:
        for label, stats in old_stats:
            if model in stats:
                rate, tokens, agent, extra = cells(stats[model])
                lines.append(f"| {model} | {label} | {stats[model]['attempts']} | {rate} | {tokens} | {agent} | {extra} | | | | | |")
        if model in new_stats:
            new = new_stats[model]
            rate, tokens, agent, extra = cells(new)
            lines.append(f"| {model} | **{current[0]}** | {new['attempts']} | {rate} | {tokens} | {agent} | {extra} | | | | | |")
            for label, stats in old_stats:
                old = stats.get(model)
                if old is None:
                    continue
                lines.append(f"| {model} | vs {label} | | | | | | | | {points(new['pass_rate'], old['pass_rate'])} | "
                             f"{relative(new['median_input_tokens'], old['median_input_tokens'])} | "
                             f"{relative(new['median_agent_seconds'], old['median_agent_seconds'])} | "
                             f"{points(new['code_fallback'], old['code_fallback'])} | "
                             f"{points(new['cached_share'], old['cached_share'])} |")
    return "\n".join(lines)


def print_comparison(label, records, folders):
    earlier = [(Path(folder).name or str(folder), load_results(folder)) for folder in folders]
    print("\n" + compare_report((label, records), earlier) + "\n", flush=True)


def summary(meta, records):
    lines = ["# Chemotion evaluation", "", f"Backend **{meta['backend']}**. Planned attempts **{meta['attempts']}**.",
             "", "| Model | Category | Tools | Pass / graded | Mean quality | Unsupported | Infrastructure errors | "
             "Median agent s | Input tokens | Median input tokens per task | Code fallback | Cached share | Scope violations | Output tokens | Reported cost | Estimated cost | Attempts with cost |",
             "|---|---|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|"]

    def tools_cell(group):
        modes = list(dict.fromkeys(r["tool_mode"] for r in group if r.get("tool_mode")))
        calls = [len(r["chemotion_tool_calls"]) for r in group if "chemotion_tool_calls" in r]
        if not modes and not calls:
            return "—"
        return f"{'/'.join(modes) or meta.get('tools') or '—'} · {statistics.median(calls):g}" if calls else "/".join(modes)

    def grouped_money(source):
        values = [r["usage"]["cost"] for r in used if r["usage"]["cost_source"] == source]
        return format(sum(values), ".8g") if values else "—"

    def tokens(key):
        values = [r["usage"][key] for r in used if r["usage"].get(key) is not None]
        return f"{sum(values):,} ({len(values)}/{len(timed)})" if values else "—"

    for model in meta["models"]:
        model_records = [r for r in records if r["model"] == model]
        for category in ["All", *dict.fromkeys(r["category"] for r in model_records)]:
            group = model_records if category == "All" else [r for r in model_records if r["category"] == category]
            graded = [r for r in group if r["quality"] is not None]
            quality = f"{statistics.mean(r['quality'] for r in graded):.1%}" if graded else "—"
            timed = [r["agent_seconds"] for r in group if "agent_seconds" in r]
            latency = f"{statistics.median(timed):.2f}" if timed else "—"
            used = [r for r in group if "usage" in r]
            cost_available = sum(r["usage"]["cost"] is not None for r in used)
            lines.append(
                f"| {model} | {category} | {tools_cell(group)} | {sum(r['status'] == 'pass' for r in graded)}/{len(graded)} | {quality} | "
                f"{sum(r['status'] == 'unsupported' for r in group)} | "
                f"{sum(r['status'] == 'infrastructure_error' for r in group)} | {latency} | "
                f"{tokens('input_tokens')} | {median_input(group)} | {percent(code_fallback(group))} | "
                f"{percent(cached_share(group))} | {'—' if scope_violations(group) is None else scope_violations(group)} | {tokens('output_tokens')} | {grouped_money('reported')} | "
                f"{grouped_money('estimated')} | {cost_available}/{len(timed)} |"
            )
    lines.extend(context_table(meta, records))
    pending = [r for r in records if r["status"] == "pending_approval"]
    if pending:
        lines.extend(["", "Awaiting Chemotion approval", ""])
        for record in pending:
            actions = ", ".join(record["pending_actions"])
            lines.append(f"- {record['model']} · {record['task']} · {record['collection']} · action {actions}")
    violations = [r for r in records if r.get("scope_violation")]
    if violations:
        lines.extend(["", "Scope violations (changes outside the task collection)", ""])
        for record in violations:
            lines.append(f"- {record['model']} · {record['task']} · {record['collection']}: "
                         + "; ".join(record["scope_violation"]))
    cleanup = [r["collection"] for r in records if (r.get("cleanup") or {}).get("removed") is False]
    if cleanup:
        lines.extend(["", "Collections requiring cleanup review", "", *(f"- {path}" for path in cleanup)])
    lines.extend(["", "Token totals show attempts with recorded usage in parentheses.",
                  f"Estimated cost currency is {meta['currency'] or 'unset'}. Reported costs use the source's currency.",
                  "Per-attempt setup, agent, model and total times are in runs.csv.", ""])
    return "\n".join(lines)


def save_outputs(out, metadata, records):
    data = {"meta": metadata, "runs": records}
    temporary = out / "results.json.tmp"
    temporary.write_text(json.dumps(data, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    temporary.replace(out / "results.json")
    fields = ("task", "category", "model", "run", "tool_mode", "chemotion_tool_calls", "status", "quality", "collection", "setup_seconds", "agent_seconds",
              "model_seconds", "total_seconds", "input_tokens", "output_tokens", "cached_tokens", "reasoning_tokens",
              "requests", "cost", "cost_source", "cleanup", "error", "scope_violation", "missing_tools", "pending_actions",
              *(f"ctx_{part}" for part in CONTEXT_PARTS))
    with (out / "runs.csv").open("w", newline="", encoding="utf-8") as file:
        writer = csv.DictWriter(file, fieldnames=fields)
        writer.writeheader()
        for row in records:
            counts = row.get("usage", {})
            writer.writerow({**{key: counts.get(key, row.get(key)) for key in fields},
                             "model_seconds": counts.get("seconds"),
                             "cleanup": json.dumps(row.get("cleanup", {})),
                             "chemotion_tool_calls": len(row["chemotion_tool_calls"]) if "chemotion_tool_calls" in row else None,
                             "missing_tools": ", ".join(row["missing_tools"]),
                             "scope_violation": "; ".join(row.get("scope_violation") or []),
                             "pending_actions": ", ".join(row.get("pending_actions", [])),
                             **{f"ctx_{part}": (row.get("context_tokens") or {}).get(part) for part in CONTEXT_PARTS}})
    (out / "summary.md").write_text(summary(metadata, records), encoding="utf-8")


def parse_args(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--backend", choices=("headless", "opencode"), default="headless")
    parser.add_argument("--model", action="append",
                        help=f"model id at the AI endpoint; repeat for several (default: {', '.join(MODELS)})")
    parser.add_argument("--runs", type=int, default=1, help="repetitions per task and model")
    parser.add_argument("--only", action="append", choices=[task.id for task in catalog.TASKS])
    parser.add_argument("--list", action="store_true", help="list tasks without contacting services")
    parser.add_argument("--tools", choices=("auto", "skill", "mcp"), default="auto",
                        help="headless backend: chemotion_api's MCP tools (mcp; auto = when the release has them) "
                             "or only execute_python with the skill (skill)")
    parser.add_argument("--timeout", type=int, default=300, help="agent timeout in seconds")
    parser.add_argument("--out", type=Path, help="new directory for evaluation reports")
    parser.add_argument("--jupyter", default="saved", help="saved JupyterLab or a URL using JUPYTER_TOKEN")
    parser.add_argument("--headless-bin", help="path to the ChemAssistant headless binary")
    parser.add_argument("--saved-chemotion", action="store_true", help="use the saved ELN instead of the local test config")
    parser.add_argument("--ai-url", help="override KI-Toolbox API URL for headless mode")
    parser.add_argument("--ai-key-env", default="KI_TOOLBOX_API_KEY",
                        help="environment variable holding the endpoint's API key (default KI_TOOLBOX_API_KEY)")
    parser.add_argument("--server-cache", action="store_true", help="allow the KI-Toolbox response cache in headless mode")
    parser.add_argument("--keep", action="store_true", help="keep the test collections")
    parser.add_argument("--no-transcripts", action="store_true")
    parser.add_argument("--pricing", type=Path, help="JSON file of fallback prices per million tokens "
                        "(default: evals/pricing-kit-local.json, KIT local aliases cost 0)")
    parser.add_argument("--no-pricing", action="store_true", help="no price estimate: cost stays unavailable")
    parser.add_argument("--opencode", default="opencode", help="OpenCode CLI path")
    parser.add_argument("--opencode-config", type=Path,
                        default=Path(os.environ.get("XDG_CONFIG_HOME", Path.home() / ".config")) / "opencode/opencode.json")
    parser.add_argument("--opencode-provider", default="ki-toolbox")
    parser.add_argument("--mcp", default="chemotion", help="name of the remote MCP entry in OpenCode")
    parser.add_argument("--compare", type=Path, action="append", metavar="DIR",
                        help="earlier result folder (repeat for more): print per model the pass rate, median input "
                             "tokens and median agent seconds against this run when it ends")
    parser.add_argument("--results", type=Path, metavar="DIR",
                        help="with --compare: compare this existing result folder, run nothing")
    parser.add_argument("--probe-mcp", action="store_true", help="show the remote MCP tools without ELN writes or model calls")
    args = parser.parse_args(argv)
    if args.runs < 1 or args.timeout < 1:
        parser.error("--runs and --timeout must be positive")
    if args.results and not args.compare:
        parser.error("--results needs --compare")
    args.model = tuple(dict.fromkeys(args.model or MODELS))
    args.no_chemotion = False
    args.verify_fixture = None
    return args


def mcp_requirements(task, tools):
    required = set(task.capabilities)
    if "create_sample" in required and "create_sample" not in tools and "create_samples" in tools:
        required.remove("create_sample")
        required.add("create_samples")
    if task.id == "analysis-read-names" and "get_element" not in tools:
        required.remove("get_element")
        required.update(("list_elements", "get_analyses"))
    return required


def output_name(args):
    """Backend, plus the tool mode for the headless backend: `headless-auto`."""
    return f"{args.backend}-{args.tools}" if args.backend == "headless" else args.backend


def main(argv=None):
    args = parse_args(argv)
    tasks = [task for task in catalog.TASKS if not args.only or task.id in args.only]
    if args.results:
        print_comparison(args.results.name, load_results(args.results), args.compare)
        return 0
    if args.list:
        for task in tasks:
            print(f"{task.category:15} {task.id}")
        print(f"{len(tasks)} tasks")
        return 0
    tools = None
    eln = None
    try:
        if args.backend == "opencode" or args.probe_mcp:
            args.opencode_config = args.opencode_config.expanduser().resolve()
            opencode_config, mcp = opencode.load_config(args.opencode_config, args.mcp)
            tools = opencode.server_tools(mcp)
            requirements = {task.id: mcp_requirements(task, tools) for task in tasks}
            if args.probe_mcp:
                print("\n".join(sorted(tools)))
                print(f"{sum(required <= tools for required in requirements.values())}/{len(tasks)} tasks supported")
                return 0
            eln = opencode.native_eln(mcp, os.environ.get("CHEMOTION_EVAL_API_TOKEN"))
            cli = shutil.which(args.opencode)
            if not cli:
                raise ValueError(f"OpenCode executable not found: {args.opencode}")
            cli = str(Path(cli).resolve())
            model_ids = opencode.model_ids(opencode_config, args.opencode_provider, args.model)
            args.verify_fixture = lambda path, identifier: opencode.server_tools(mcp, fixture=(path, identifier))
            needed = set().union(*requirements.values())
            support = {"get_chemotion_guide", "server_info", "list_collections", "list_elements", "get_element",
                       "search_samples", "search_reactions", "get_collection", "get_sample"}
            permitted = tools & (needed | support)

            def backend(model, prompt):
                if eln is not None:
                    prompt += " If the ELN requires approval, submit the requested change once and report that it is pending."
                return opencode.run_opencode(cli, model_ids[model], prompt, args.timeout, opencode_config,
                                             args.opencode_config, args.mcp, permitted)
        currency, rates = currency_or_rates(None if args.no_pricing else args.pricing or DEFAULT_PRICING)
    except (OSError, KeyError, ValueError, RuntimeError) as exc:
        raise SystemExit(f"Evaluation configuration: {exc}") from None

    runnable = tools is None or any(required <= tools for required in requirements.values())
    fixtures = None
    if runnable:
        args.no_chemotion = eln is not None
        config = base.build_config(args)
        if eln is not None:
            config = dataclasses.replace(config, **eln)
        endpoint = args.ai_url or base.KI_TOOLBOX_URL
        key = os.environ.get(args.ai_key_env) or (
            config.ai_token if config.ai_url.rstrip("/") == endpoint.rstrip("/") else ""
        )
        config = dataclasses.replace(config, agent="api", ai_url=endpoint, ai_token=key)
        if args.backend == "headless":
            if not config.ai_token:
                raise SystemExit(f"Set {args.ai_key_env} or save a KI-Toolbox token in ChemAssistant.")

            def backend(model, prompt):
                return native_run(config, program, model, prompt, args.timeout, args.server_cache, args.tools)

        program = base.headless_program(args.headless_bin)
        try:
            fixtures = Fixtures(config, program)
            fixtures.call("ping", "")
        except Exception as exc:
            if fixtures is not None:
                fixtures.close()
            hint = (" Set CHEMOTION_EVAL_API_TOKEN to a REST API token for the same ELN and MCP account."
                    if eln is not None and "Login to Chemotion failed" in str(exc) else "")
            raise SystemExit(f"Cannot reach the fixture ELN through JupyterLab: {exc}{hint}") from None

    now = dt.datetime.now(dt.timezone.utc)
    out = args.out or base.ROOT / "evals" / "results" / f"chemotion-{output_name(args)}-{now:%Y%m%dT%H%M%S%fZ}"
    try:
        out.mkdir(parents=True, exist_ok=False)
        records = []
        metadata = {"models": args.model, "backend": args.backend, "started": now.isoformat(),
                    "tasks": [task.id for task in tasks], "currency": currency, "rates": rates,
                    "attempts": len(tasks) * len(args.model) * args.runs, "timeout": args.timeout,
                    "catalog_sha256": hashlib.sha256(Path(catalog.__file__).read_bytes()).hexdigest(),
                    "chemotion_api": fixtures.assistant.release if fixtures else None,
                    "commit": base._git_commit(), "mcp_tools": sorted(tools) if tools is not None else None,
                    "model_ids": model_ids if tools is not None else None,
                    "tools": args.tools if args.backend == "headless" else None,
                    "server_cache_allowed": args.server_cache if tools is None else None}
        print(f"{metadata['attempts']} planned attempts → {out}", flush=True)
        for repeat in range(1, args.runs + 1):
            for index, task in enumerate(tasks):
                order = args.model if (repeat + index) % 2 else tuple(reversed(args.model))
                missing = requirements[task.id] - tools if tools is not None else set()
                for model in order:
                    record = run_attempt(fixtures, task, model, repeat, backend, args, rates.get(model), missing)
                    records.append(record)
                    save_outputs(out, metadata, records)
                    print(f"[{len(records)}/{metadata['attempts']}] {model} {task.id} → {record['status']}", flush=True)
                    if record["status"] == "infrastructure_error" and args.verify_fixture is not None:
                        # Keep a mismatch from causing another model call or a stream of identical mistakes.
                        print(record["error"], flush=True)
                        return 2
    except KeyboardInterrupt:
        print("Interrupted. Completed attempts were saved.")
        return 130
    finally:
        if fixtures is not None:
            fixtures.close()
    print(f"Reports in {out}")
    if args.compare:
        print_comparison(out.name, records, args.compare)
    if not any(record["quality"] is not None for record in records):
        return 2
    return int(any(record["status"] not in ("pass", "unsupported")
                   or (record.get("cleanup") or {}).get("removed") is False for record in records))


if __name__ == "__main__":
    raise SystemExit(main())
