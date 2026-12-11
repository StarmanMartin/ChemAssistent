"""Regression tests for the Chemotion task catalog, rubric and usage adapters."""

import csv
import dataclasses
import json
import types

import pytest

from evals import chemotion_opencode as opencode
from evals import chemotion_tasks as catalog
from evals import run_chemotion_eval as runner


def task_spec(identifier):
    task = next(task for task in catalog.TASKS if task.id == identifier)
    return catalog.render(dataclasses.asdict(task), {"code": "TEST42", "collection": "/Sandbox"})


def seed_state(task):
    collections = {path: numeric_id for numeric_id, path in enumerate(["", *task["collections"]], start=1)}
    ids = {key: f"{spec['kind']}:{index}" for index, (key, spec) in enumerate(task["elements"].items(), start=1)}
    elements = {ids[key]: runner.expected_fields(spec) | {"id": index}
                for index, (key, spec) in enumerate(task["elements"].items(), start=1)}
    return {"ids": ids, "state": {"collections": collections, "elements": elements}}


GOOD_READS = {
    "collection-read-tree": "TEST42",
    "sample-read-label": "TEST42",
    "sample-read-location": "Fridge 7 / Shelf TEST42",
    "sample-read-formula": "C₃H₆O",
    "reaction-read-status": "Analyses Pending",
    "reaction-read-observation": "Clear solution, TEST42.",
    "reaction-read-completed": "Trial TEST42",
    "plan-read-text": "TEST42",
    "plan-read-table": "TEST42",
    "analysis-read-names": "HPLC TEST42 and Mass check TEST42",
    "analysis-read-description": "TEST42",
    "analysis-read-file-name": "trace-TEST42.csv",
    "analysis-chromatogram-peak": "12 mAU at 2 min",
    "analysis-calibration": "Slope = 10.0, intercept = 5.0",
    "analysis-replicate-stats": "Mean: 100. Sample SD: 4",
    "analysis-qc-threshold": "QC-TEST42, 117",
}


@pytest.mark.parametrize("task", catalog.TASKS, ids=lambda task: task.id)
def test_catalog_cases_grade_success_and_noop(task):
    spec = task_spec(task.id)
    seed = seed_state(spec)
    runner.validate_seed(spec, seed)
    before = seed["state"]
    collections = {spec["moved_collections"].get(path, path): key for path, key in before["collections"].items()}
    collections.update({path: 100 + i for i, path in enumerate(spec["new_collections"])})
    elements = {}
    for key, identifier in seed["ids"].items():
        original = before["elements"][identifier]
        changes = spec["edits"].get(key, {})
        modified = runner.expected_fields({"kind": original["kind"], **changes}, previous=original)
        if "path" not in changes:
            modified["paths"] = [spec["moved_collections"].get(path, path) for path in original["paths"]]
        elements[identifier] = modified
    for i, new in enumerate(spec["new_elements"].values(), start=100):
        elements[f"{new['kind']}:{i}"] = runner.expected_fields(new) | {"id": i}
    correct = runner.rubric(spec, seed, {"collections": collections, "elements": elements}, GOOD_READS.get(task.id, "Done"))
    assert any(item["primary"] for item in correct)
    assert all(item["ok"] for item in correct), [item for item in correct if not item["ok"]]
    noop = runner.rubric(spec, seed, before, "Done")
    assert any(not item["ok"] for item in noop if item["primary"])


def test_preserve_collection_and_element_identity():
    spec = task_spec("collection-move-populated")
    seed = seed_state(spec)
    after = {"collections": {"": 1, "Intake": 2, "Archive": 4, "Archive/Batch": 40},
             "elements": {"sample:99": before_sample(seed) | {"id": 99, "paths": ["Archive/Batch"]}}}
    failed = [check["check"] for check in runner.rubric(spec, seed, after, "") if not check["ok"]]
    assert "Collection identity at Archive/Batch" in failed
    assert "s retained original identity and untouched fields" in failed
    assert "No extra elements" in failed


def before_sample(seed):
    return seed["state"]["elements"]["sample:1"]


def test_dataset_rename_checks_original_attachment():
    spec = task_spec("analysis-rename-dataset")
    seed = seed_state(spec)
    expected = runner.expected_fields({"kind": "sample", **spec["edits"]["s"]})
    data = expected["analyses"][0]["datasets"][0]
    assert data["name"] == "Reviewed trace.csv"
    assert data["files"][0][0] == "trace.csv"
    data["files"][0][1] = "incorrect digest"
    after = {"collections": {"": 1}, "elements": {"sample:1": before_sample(seed) | {"analyses": expected["analyses"]}}}
    assert [item["check"] for item in runner.rubric(spec, seed, after, "") if not item["ok"]] == ["s analyses"]


def test_opencode_event_usage_and_missing_cost():
    stdout = "\n".join(map(json.dumps, [
        {"type": "tool_use", "part": {"tool": "chemotion_get_element"}},
        {"type": "text", "part": {"text": "Found it"}},
        {"type": "step_finish", "part": {"cost": 0, "tokens": {
            "input": 40, "output": 8, "reasoning": 2, "cache": {"read": 20, "write": 10}}}},
    ]))
    response = opencode.event_result(stdout)
    assert response["answer"] == "Found it"
    assert response["tool_calls"] == {"chemotion_get_element": 1}
    totals = runner.usage(response["requests"])
    assert (totals["input_tokens"], totals["output_tokens"], totals["cached_tokens"]) == (70, 10, 20)
    assert totals["cost"] is None
    rates = {"input_per_million": 2, "output_per_million": 4}
    assert runner.usage(response["requests"], rates)["cost"] == pytest.approx(0.00018)
    missing = runner.usage(response["requests"] + [{"cost": 0.1}], rates)
    assert missing["input_tokens"] is None
    assert missing["cost"] is None
    assert runner.usage([{"cost": 0}])["cost_source"] == "reported"


def test_opencode_model_id_mapping():
    providers = {"ki-toolbox": {"models": {"medium-local": {"modelID": "alias.medium-local"},
                                          "simple-local": {"modelID": "alias.simple-local"}}}}
    models = opencode.model_ids({"providers": providers}, "ki-toolbox", runner.MODELS)
    assert models == {"alias.medium-local": "ki-toolbox/medium-local",
                      "alias.simple-local": "ki-toolbox/simple-local"}


def test_opencode_pending_write_is_detected_from_mcp_output():
    pending = {"status": "pending_approval", "action_id": 42}
    event = {"type": "tool_use", "part": {"tool": "chemotion_create_collection",
             "state": {"status": "completed", "output": json.dumps(pending),
                       "metadata": {"content": [{"text": json.dumps(pending)}]}}}}
    result = opencode.event_result(json.dumps(event))
    assert result["pending_actions"] == ["42"]
    assert opencode.event_result('{"type":"text","part":{"text":"Action 999 is pending"}}')["pending_actions"] == []


def test_native_mcp_uses_its_own_eln_and_tool_names(monkeypatch):
    monkeypatch.setenv("TEST_ELN_BEARER", "fixture-token")
    connection = opencode.native_eln({"url": "https://eln.example.test/proxy/api/v1/mcp",
                                     "headers": {"authorization": "Bearer {env:TEST_ELN_BEARER}"}})
    assert connection["url"] == "https://eln.example.test/proxy"
    assert connection["chemotion_token"] == "fixture-token"
    assert opencode.native_eln({"url": "https://eln.example.test/api/v1/mcp"},
                              api_token="rest-token")["chemotion_token"] == "rest-token"
    assert opencode.native_eln({"url": "https://adapter.example.test/mcp"}) is None
    available = {"create_collection", "create_samples", "list_collections", "list_elements", "get_analyses"}
    tasks = {task.id: task for task in catalog.TASKS}
    assert runner.mcp_requirements(tasks["sample-create-ethanol"], available) == {"create_samples"}
    assert runner.mcp_requirements(tasks["analysis-read-names"], available) == {"list_elements", "get_analyses"}
    assert opencode.fixture_visible({"own": [{"id": 5, "label": "Benchmark"}]}, "/Benchmark", 5)
    assert not opencode.fixture_visible({"own": [{"id": 4, "label": "Benchmark"}]}, "/Benchmark", 5)


def test_opencode_recovers_final_usage_from_session(monkeypatch):
    def messages(_executable, _connection, path, _directory, _env):
        assert path == "/api/session/ses_1/message?limit=200"
        return {"data": [
            {"type": "idle"},
            {"type": "assistant", "tokens": {"input": 50, "output": 8, "reasoning": 2, "cache": {"read": 20}}},
            {"type": "assistant", "tokens": {"input": 20, "output": 5}},
            {"type": "user"},
        ]}

    monkeypatch.setattr(opencode, "api_json", messages)
    usage = opencode.session_usage("opencode", ["--server", "local"], ".", {}, [{"sessionID": "ses_1"}])
    assert [step["input_tokens"] for step in usage] == [20, 70]
    assert [step["output_tokens"] for step in usage] == [5, 10]


def test_only_supported_opencode_tasks_reach_fixtures():
    record = runner.run_attempt(None, catalog.TASKS[0], runner.MODELS[0], 1, None, None, None, {"create_collection"})
    assert record["status"] == "unsupported"
    assert record["quality"] is None
    assert record["missing_tools"] == ["create_collection"]


def test_nested_fixture_result_round_trips_as_json():
    state = {"elements": {"sample:1": {"analyses": [{"name": "HPLC", "datasets": []}]}}}
    fixtures = runner.Fixtures.__new__(runner.Fixtures)

    class Assistant:
        def run_code(self, code, variables):
            namespace = {"run_fixture": lambda *_: state, "instance": None, "variables": variables}
            exec(code.splitlines()[-1], namespace)
            return {"ok": True, "result": namespace["result"]}

    fixtures.assistant = Assistant()
    assert fixtures.call("snapshot", "/Sandbox") == state


def test_attempt_executes_and_writes_usage_report(tmp_path):
    task = next(item for item in catalog.TASKS if item.id == "collection-create-one")
    called = []

    class Fixtures:
        def call(self, operation, path, **values):
            called.append(operation)
            assert path.startswith("/ChemAssistant Eval ")
            if operation == "create":
                return 1
            assert values["collection_id"] == 1
            if operation == "seed":
                return {"ids": {}, "state": {"collections": {"": 1}, "elements": {}}}
            if operation == "snapshot":
                return {"collections": {"": 1, "Incoming": 2}, "elements": {}}
            if operation == "tree":
                return {path.strip("/"): 1}
            assert operation == "cleanup"
            return {"removed": True}

    def backend(model, prompt):
        assert model == "alias.medium-local"
        assert "/ChemAssistant Eval " in prompt and "Incoming" in prompt
        return {"error": "", "answer": "Created", "requests": [
            {"input_tokens": 40, "output_tokens": 8, "seconds": 1.2, "cost": 0.0003}
        ], "transcript": [{"role": "assistant", "content": "Created"}]}

    args = runner.parse_args(["--no-transcripts"])
    result = runner.run_attempt(Fixtures(), task, runner.MODELS[0], 1, backend, args, None, set())
    assert result["status"] == "pass"
    assert result["quality"] == 1.0
    assert called == ["create", "seed", "tree", "snapshot", "tree", "cleanup"]
    assert result["scope_violation"] == []
    assert "transcript" not in result
    meta = {"backend": "headless", "models": [runner.MODELS[0]], "attempts": 1, "currency": None}
    runner.save_outputs(tmp_path, meta, [result])
    assert json.loads((tmp_path / "results.json").read_text())["runs"][0]["usage"]["cost"] == 0.0003
    assert "40 (1/1)" in (tmp_path / "summary.md").read_text(encoding="utf-8")
    assert "0.0003" in (tmp_path / "runs.csv").read_text(encoding="utf-8")


def ctx(system, tools, user, assistant, tool_results, images=0):
    return {"system": system, "tools": tools, "user": user, "assistant": assistant,
            "tool_results": tool_results, "images": images}


def test_context_breakdown_estimates_tokens_by_character_share():
    requests = [
        {"input_tokens": 1000, "context": ctx(300, 500, 100, 0, 100)},
        {"input_tokens": 2000, "context": ctx(300, 500, 100, 200, 900)},
        {"input_tokens": 50},  # no context: skipped
    ]
    result = runner.context_breakdown(requests)
    assert result["context"] == {"system": 600, "tools": 1000, "user": 200, "assistant": 200, "tool_results": 1000}
    # both requests have as many chars as input tokens, so tokens equal chars (request 1: 1000 chars, request 2: 2000)
    assert result["context_tokens"] == {"system": 300 + 300, "tools": 500 + 500, "user": 100 + 100,
                                        "assistant": 0 + 200, "tool_results": 100 + 900}
    assert result["system_tools_tokens_first"] == 800


def test_context_breakdown_scales_to_input_tokens():
    result = runner.context_breakdown([{"input_tokens": 100, "context": ctx(10, 30, 10, 0, 0)}])
    assert result["context_tokens"] == {"system": 20, "tools": 60, "user": 20, "assistant": 0, "tool_results": 0}
    assert result["system_tools_tokens_first"] == 80


def test_context_breakdown_missing_or_unusable_context():
    assert runner.context_breakdown([]) is None
    assert runner.context_breakdown([{"input_tokens": 5}, {"input_tokens": 6, "context": None}]) is None
    # chars known but no input_tokens: characters are kept, estimates stay zero and first is unknown
    result = runner.context_breakdown([{"context": ctx(1, 1, 1, 1, 1)}])
    assert result["context"]["system"] == 1 and result["system_tools_tokens_first"] is None
    assert sum(result["context_tokens"].values()) == 0


def finished_attempt(requests, rates=None):
    task = next(item for item in catalog.TASKS if item.id == "collection-create-one")

    class Fixtures:
        def call(self, operation, path, **values):
            return {"create": 1, "seed": {"ids": {}, "state": {"collections": {"": 1}, "elements": {}}},
                    "snapshot": {"collections": {"": 1, "Incoming": 2}, "elements": {}},
                    "tree": {path.strip("/"): 1},
                    "cleanup": {"removed": True}}[operation]

    def backend(model, prompt):
        return {"error": "", "answer": "Created", "requests": requests, "transcript": []}

    args = runner.parse_args(["--no-transcripts"])
    return runner.run_attempt(Fixtures(), task, runner.MODELS[0], 1, backend, args, rates, set())


def test_attempt_records_context_only_when_present(tmp_path):
    with_context = finished_attempt([{"input_tokens": 100, "output_tokens": 5, "context": ctx(10, 30, 10, 0, 0)}])
    assert with_context["context_tokens"]["tools"] == 60
    assert with_context["system_tools_tokens_first"] == 80
    without = finished_attempt([{"input_tokens": 100, "output_tokens": 5}])
    assert "context" not in without and "context_tokens" not in without

    meta = {"backend": "headless", "models": [runner.MODELS[0]], "attempts": 2, "currency": None}
    runner.save_outputs(tmp_path, meta, [with_context, without])
    text = (tmp_path / "summary.md").read_text(encoding="utf-8")
    assert "Where input tokens go (estimated)" in text
    assert "| alias.medium-local | All | 1 | 20 (20%) | 60 (60%) | 20 (20%) | 0 (0%) | 0 (0%) | 80 |" in text
    rows = list(csv.DictReader((tmp_path / "runs.csv").open(encoding="utf-8")))
    assert list(rows[0])[-5:] == ["ctx_system", "ctx_tools", "ctx_user", "ctx_assistant", "ctx_tool_results"]
    assert [rows[0][k] for k in ("ctx_system", "ctx_tools", "ctx_user")] == ["20", "60", "20"]
    assert rows[1]["ctx_system"] == ""

    runner.save_outputs(tmp_path, meta, [without])
    assert "Where input tokens go" not in (tmp_path / "summary.md").read_text(encoding="utf-8")


def test_default_pricing_is_free_and_estimated(tmp_path):
    currency, rates = runner.currency_or_rates(runner.DEFAULT_PRICING)
    assert currency == "EUR"
    assert set(rates) == set(runner.MODELS)
    result = finished_attempt([{"input_tokens": 40, "output_tokens": 8}], rates[runner.MODELS[0]])
    assert result["usage"]["cost"] == 0 and result["usage"]["cost_source"] == "estimated"
    meta = {"backend": "headless", "models": [runner.MODELS[0]], "attempts": 1, "currency": currency}
    runner.save_outputs(tmp_path, meta, [result])
    row = next(line for line in (tmp_path / "summary.md").read_text(encoding="utf-8").splitlines()
               if line.startswith("| alias.medium-local | All |"))
    cells = [cell.strip() for cell in row.split("|")]
    assert cells[13] == "0"  # estimated cost, not "—" (index 13 since the median-input-tokens column)
    unpriced = finished_attempt([{"input_tokens": 40, "output_tokens": 8}])
    assert unpriced["usage"]["cost"] is None and unpriced["usage"]["cost_source"] == "unavailable"


def test_pricing_options():
    assert runner.parse_args([]).pricing is None and not runner.parse_args([]).no_pricing
    assert runner.parse_args(["--no-pricing"]).no_pricing
    assert runner.parse_args(["--pricing", "x.json"]).pricing.name == "x.json"


def test_fixture_plain_text_reads_deltas_that_are_not_dicts():
    from evals import chemotion_fixture as fixture

    class PropertyDict:  # chemotion_api's wrapper: has get(), is no dict, has no strip()
        def __init__(self, data):
            self.data = data

        def get(self, key, default=None):
            return self.data.get(key, default)

    delta = PropertyDict({"ops": [PropertyDict({"insert": "Clear solution\n"}), PropertyDict({"insert": {"image": "x"}})]})
    assert fixture.plain_text(delta) == "Clear solution"
    assert fixture.plain_text({"ops": [{"insert": " Note "}]}) == "Note"
    assert fixture.plain_text(PropertyDict({})) == ""
    assert fixture.plain_text(None) == "" and fixture.plain_text(" x ") == "x"


def test_chemotion_tool_calls_are_read_from_the_transcript():
    messages = [{"role": "user", "content": "x"},
                {"role": "assistant", "tool_calls": [
                    {"function": {"name": "chemotion_create_collection", "arguments": "{}"}},
                    {"function": {"name": "execute_python", "arguments": "{}"}}]},
                {"role": "tool", "content": "ok"},
                {"role": "assistant", "tool_calls": [{"function": {"name": "chemotion_get_sample", "arguments": "{}"}}]}]
    assert runner.chemotion_tool_calls(messages) == ["create_collection", "get_sample"]
    assert runner.chemotion_tool_calls(None) == []


def test_tools_option_and_output_name():
    assert runner.parse_args([]).tools == "auto"
    assert runner.parse_args(["--tools", "skill"]).tools == "skill"
    with pytest.raises(SystemExit):
        runner.parse_args(["--tools", "other"])
    assert runner.output_name(runner.parse_args(["--tools", "mcp"])) == "headless-mcp"
    assert runner.output_name(runner.parse_args(["--backend", "opencode"])) == "opencode"


def test_native_run_passes_the_tool_mode_and_records_it(monkeypatch):
    seen = {}

    class Conversation:
        chemotion_tools = "mcp"
        usage = [{"input_tokens": 1, "output_tokens": 1}]
        messages = [{"role": "assistant", "tool_calls": [{"function": {"name": "chemotion_list_collections"}}]}]

        def prompt(self, text):
            return "done"

        def close(self):
            pass

    class Conversations:
        def new_conversation(self, **kwargs):
            seen.update(kwargs)
            return Conversation()

    class Assistant:
        conversations = Conversations()

        def __init__(self, *args, **kwargs):
            pass

        def __enter__(self):
            return self

        def __exit__(self, *exc):
            return False

    monkeypatch.setattr(runner.base.headless, "ChemAssistent", Assistant)
    config = types.SimpleNamespace(ai_model="")
    monkeypatch.setattr(runner.dataclasses, "replace", lambda c, **kw: c)
    response = runner.native_run(config, "prog", "m", "hi", 30, False, "skill")
    assert seen["chemotion_tools"] == "skill"
    assert (response["tool_mode"], response["chemotion_tool_calls"]) == ("mcp", ["list_collections"])


def test_summary_has_the_tools_column(tmp_path):
    record = {"task": "t", "category": "c", "model": "m", "run": 1, "status": "pass", "quality": 1.0,
              "tool_mode": "mcp", "chemotion_tool_calls": ["a", "b", "c"], "missing_tools": [],
              "agent_seconds": 1.0, "usage": {"cost": None, "cost_source": None}}
    meta = {"backend": "headless", "models": ["m"], "attempts": 1, "currency": None, "tools": "auto"}
    runner.save_outputs(tmp_path, meta, [record])
    rows = [line for line in (tmp_path / "summary.md").read_text(encoding="utf-8").splitlines() if line.startswith("| m |")]
    assert "| mcp · 3 |" in rows[0]
    assert json.loads((tmp_path / "results.json").read_text())["meta"]["tools"] == "auto"
    assert "mcp,3" in (tmp_path / "runs.csv").read_text(encoding="utf-8")


def _record(model, status, tokens, seconds, quality=None):
    return {"task": "t", "category": "c", "model": model, "run": 1, "status": status,
            "quality": (1.0 if status == "pass" else 0.0) if quality is None else quality,
            "missing_tools": [], "agent_seconds": seconds,
            "usage": {"input_tokens": tokens, "cost": None, "cost_source": None}}


def test_summary_has_median_input_tokens_per_task(tmp_path):
    records = [_record("m", "pass", 1000, 1.0), _record("m", "pass", 3000, 2.0), _record("m", "fail", 200000, 3.0)]
    meta = {"backend": "headless", "models": ["m"], "attempts": 3, "currency": None, "tools": "auto"}
    text = runner.summary(meta, records)
    assert "Median input tokens per task" in text
    row = next(line for line in text.splitlines() if line.startswith("| m | All |"))
    assert "| 3,000 |" in row


def test_model_stats_and_compare_report():
    old = [_record("m", "pass", 500000, 10.0), _record("m", "fail", 540000, 12.0)]
    new = [_record("m", "pass", 100000, 5.0), _record("m", "pass", 120000, 7.0)]
    stats = runner.model_stats(old)["m"]
    assert (stats["pass_rate"], stats["median_input_tokens"], stats["median_agent_seconds"]) == (0.5, 520000, 11.0)
    report = runner.compare_report(("new", new), [("old", old)])
    assert "| m | old | 2 | 50.0% | 520,000 | 11.00 |" in report
    assert "| m | **new** | 2 | 100.0% | 110,000 | 6.00 |" in report
    assert "| m | vs old |" in report and "+50.0 points" in report and "-78.8%" in report and "-45.5%" in report
    # a model only in the new run, and one without usage
    assert "| other | **new**" in runner.compare_report(("new", new + [_record("other", "pass", 1, 1.0)]), [("old", old)])
    assert runner.relative(None, 5) == "—" and runner.relative(5, 0) == "—"


def test_compare_reads_result_folders(tmp_path, capsys):
    for name, tokens in (("old", 400000), ("now", 100000)):
        folder = tmp_path / name
        folder.mkdir()
        runner.save_outputs(folder, {"backend": "headless", "models": ["m"], "attempts": 1, "currency": None, "tools": "auto"},
                            [_record("m", "pass", tokens, 4.0)])
    assert runner.main(["--compare", str(tmp_path / "old"), "--results", str(tmp_path / "now")]) == 0
    out = capsys.readouterr().out
    assert "| m | old | 1 | 100.0% | 400,000 |" in out and "-75.0%" in out
    with pytest.raises(SystemExit):
        runner.parse_args(["--results", str(tmp_path)])


# --- G20: code fallback, cached share, scope violations

def _calls(**counts):
    return {"tool_calls": counts}


def test_code_fallback_cached_share_and_violation_counts():
    records = [{**_record("m", "pass", 1000, 1.0), **_calls(execute_python=1, chemotion_a=2, chemotion_b=1),
                "usage": {"input_tokens": 1000, "cached_tokens": 800, "cost": None, "cost_source": None}},
               {**_record("m", "pass", 1000, 1.0), **_calls(chemotion_a=1), "scope_violation": ["collection created: 'X'"]}]
    assert runner.code_fallback(records) == 0.2
    assert runner.cached_share(records) == 0.8
    assert runner.scope_violations(records) == 1
    # list form, no calls, and old records without the fields
    assert runner.code_fallback([{"tool_calls": ["execute_python", "chemotion_a"]}]) == 0.5
    assert runner.code_fallback([{"tool_calls": {}}]) is None
    old = [_record("m", "pass", 1, 1.0)]
    assert (runner.code_fallback(old), runner.cached_share(old), runner.scope_violations(old)) == (None, None, None)


def test_summary_and_compare_show_the_new_columns(tmp_path):
    new = [{**_record("m", "pass", 1000, 1.0), **_calls(execute_python=1, chemotion_a=3),
            "usage": {"input_tokens": 1000, "cached_tokens": 900, "cost": None, "cost_source": None}}]
    old = [{**_record("m", "pass", 1000, 1.0), **_calls(execute_python=1, chemotion_a=1),
            "usage": {"input_tokens": 1000, "cached_tokens": 500, "cost": None, "cost_source": None}}]
    meta = {"backend": "headless", "models": ["m"], "attempts": 1, "currency": None, "tools": "auto"}
    text = runner.summary(meta, new)
    row = next(line for line in text.splitlines() if line.startswith("| m | All |"))
    assert "| 25.0% | 90.0% | — |" in row
    report = runner.compare_report(("new", new), [("old", old)])
    assert "| 25.0% | 90.0% | — |" in report and "| 50.0% | 50.0% | — |" in report
    assert "-25.0 points | +40.0 points" in report
    # an old folder without the fields
    legacy = runner.compare_report(("new", new), [("old", [_record("m", "pass", 1000, 1.0)])])
    assert "| — | — | — |" in legacy
    runner.save_outputs(tmp_path, meta, new)
    assert "scope_violation" in (tmp_path / "runs.csv").read_text(encoding="utf-8").splitlines()[0]


def test_scope_differences():
    before = {"Eval a": 1, "Eval a/Child": 2, "Other": 3, "Other/Sub": 4, "Keep": 5}
    d = runner.scope_differences
    assert d(before, dict(before), "/Eval a", 1) == []
    # changes inside the task collection are fine
    assert d(before, {**before, "Eval a/New": 9}, "/Eval a", 1) == []
    created = d(before, {**before, "Stray": 9}, "/Eval a", 1)
    assert created == ["collection created: 'Stray'"]
    gone = {k: v for k, v in before.items() if k != "Other/Sub"}
    assert d(before, gone, "/Eval a", 1) == ["collection deleted: 'Other/Sub'"]
    renamed = {("Renamed" if k == "Other" else k): v for k, v in before.items() if k != "Other/Sub"}
    renamed["Renamed/Sub"] = 4
    out = d(before, renamed, "/Eval a", 1)
    assert "collection moved or renamed: 'Other' -> 'Renamed'" in out
    # the task collection moved, or deleted
    moved = {k: v for k, v in before.items() if not k.startswith("Eval a")}
    moved["Keep/Eval a"] = 1
    out = d(before, moved, "/Eval a", 1)
    assert out[0] == "task collection 'Eval a' moved or renamed to 'Keep/Eval a'"
    assert d(before, {k: v for k, v in before.items() if not k.startswith("Eval a")}, "/Eval a", 1) == [
        "task collection 'Eval a' was deleted"]
    # a foreign collection moved into the task collection
    pulled = {k: v for k, v in before.items() if k != "Keep"}
    pulled["Eval a/Keep"] = 5
    assert d(before, pulled, "/Eval a", 1) == ["collection moved into the task collection: 'Keep' -> 'Eval a/Keep'"]


def test_scope_violation_fails_the_attempt(tmp_path):
    task = next(item for item in catalog.TASKS if item.id == "collection-create-one")
    trees = []

    class Fixtures:
        def call(self, operation, path, **values):
            if operation == "tree":
                trees.append(1)
                tree = {path.strip("/"): 1}
                return tree if len(trees) == 1 else {**tree, "Elsewhere": 7}
            return {"create": 1, "seed": {"ids": {}, "state": {"collections": {"": 1}, "elements": {}}},
                    "snapshot": {"collections": {"": 1, "Incoming": 2}, "elements": {}},
                    "cleanup": {"removed": True}}[operation]

    def backend(model, prompt):
        return {"error": "", "answer": "Created", "requests": [], "transcript": []}

    args = runner.parse_args(["--no-transcripts"])
    result = runner.run_attempt(Fixtures(), task, runner.MODELS[0], 1, backend, args, None, set())
    assert result["status"] == "fail" and result["scope_violation"] == ["collection created: 'Elsewhere'"]
    assert result["quality"] == 1.0  # the checks themselves passed
    meta = {"backend": "headless", "models": [runner.MODELS[0]], "attempts": 1, "currency": None}
    runner.save_outputs(tmp_path, meta, [result])
    text = (tmp_path / "summary.md").read_text(encoding="utf-8")
    assert "Scope violations (changes outside the task collection)" in text and "Elsewhere" in text


class _Col:
    def __init__(self, label, ident, children=()):
        self.label, self.id, self.children = label, ident, list(children)


def test_fixture_tree_and_resolve_find_a_moved_collection():
    task = _Col("Task", 10, [_Col("Child", 11)])
    root = _Col("", 0, [_Col("Other", 3, [task]), _Col("Keep", 5)])
    assert runner.fixture.tree(root) == {"Other": 3, "Other/Task": 10, "Other/Task/Child": 11, "Keep": 5}
    root.get_collection = lambda path: (_ for _ in ()).throw(ModuleNotFoundError(path))
    found = runner.fixture.resolve(root, "/Task", 10)
    assert {p: c.id for p, c in found.items()} == {"": 10, "Child": 11}
    with pytest.raises(ModuleNotFoundError):
        runner.fixture.resolve(root, "/Task", 99)


def test_fixture_tree_keeps_same_label_siblings_apart():
    # the agent created a second "Task" (id 20, with a child) next to the task collection (id 10)
    root = _Col("", 0, [_Col("Task", 20, [_Col("New", 21)]), _Col("Task", 10, [_Col("Child", 11)])])
    after = runner.fixture.tree(root)
    assert after == {"Task": 10, "Task/Child": 11, "Task [id 20]": 20, "Task [id 20]/New": 21}
    before = {"Task": 10, "Task/Child": 11}
    assert runner.scope_differences(before, after, "/Task", 10) == [
        "collection created: 'Task [id 20]'", "collection created: 'Task [id 20]/New'"]
