"""Compatibility fixtures for go/internal/jobs (dev tooling, never run by the app or by Go).

    .venv/bin/python go/testdata/compat/make_jobs.py            # (re)write the fixtures
    .venv/bin/python go/testdata/compat/make_jobs.py --check D  # verify what the Go test wrote

Writing uses the Python jobs.py with a throwaway state directory: `jobs/jobs.json` is a registry the
Python Jobs class wrote (with a key it does not know, notified/stopped, delivered jobs), `jobs/reports.json`
the texts `report()` makes for a list of inputs, `jobs/info.json` what `info()` says about its finished jobs.
`--check D` reads D/state/chem-assistent/jobs.json (written by Go's TestCompatWrite with
CHEMASSISTENT_COMPAT_OUT=D after it read the fixture and went on with Cancel/Update/MarkDelivered) with
the Python code, and compares D/info.txt (Go's info() of the same file) with Python's.
"""
from __future__ import annotations

import json
import os
import stat
import sys
import tempfile
from pathlib import Path

HERE = Path(__file__).resolve().parent
PYTHON = HERE / "python"  # frozen copy of the Python modules these generators use
FIXTURES = HERE / "jobs"


def load(state: Path):
    os.environ["XDG_STATE_HOME"] = str(state)
    os.environ["XDG_CONFIG_HOME"] = str(state / "config")
    sys.path.insert(0, str(PYTHON))
    import jobs

    jobs.JOBS_FILE = state / "chem-assistent" / "jobs.json"

    def no_config():
        raise ValueError("no config")

    jobs.load_config = no_config
    return jobs


def job(**changes) -> dict:
    base = {"id": "job-000001", "conversation": "conv-1", "purpose": "A long calculation ü",
            "server": "http://jupyter.test", "folder": "ChemAssistent/conv-1", "kernel": "k1",
            "notebook_url": "http://jupyter.test/lab/tree/jobs/job-000001.ipynb",
            "started": 1000.5, "state": "running", "finished": None, "report": "", "delivered": False,
            "problem": "", "wake": True}
    base.update(changes)
    return base


def registry(jobs_module) -> None:
    j = jobs_module.Jobs(lambda: None)
    j.add(job(id="job-000001"))
    j.add(job(id="job-000002", state="done", finished=4102444800.0, report="It ran.\nSecond line – ü", delivered=True))
    j.add(job(id="job-000003", conversation="conv-2", state="cancelling", wake=False, purpose=""))
    j.add(job(id="job-000004", state="failed", finished=4102444900.0, problem="connection refused", notified=True))
    j.add(job(id="job-000005", state="cancelled", finished=1200.0, wake=False, stopped=True, report="stopped"))
    j.add(job(id="job-000006", state="lost", finished=1500.0, future={"nested": [1, 2.5, None, True, "ü"]}))
    j.update("job-000001", problem="slow server")


STATUS = {"started": 1000.0, "finished": 1125.0, "state": "done", "error": "", "output": "progress\n",
          "output_chars": 9, "result": "42", "figures": []}
REPORT_CASES = {
    "done": (job(state="done", started=1000.0, finished=1125.0), dict(STATUS), {"downloaded": [], "notes": []}),
    "done_no_result": (job(state="done", started=1000.0, finished=1125.0), {**STATUS, "result": ""}, {}),
    "failed": (job(state="failed", started=1000.0, finished=1010.0),
               {**STATUS, "state": "failed", "error": "MemoryError\nTraceback (most recent call last): ä", "result": ""}, {}),
    "failed_no_error": (job(state="failed", started=1000.0, finished=1010.0), {"state": "failed"}, {}),
    "cancelled": (job(state="cancelled", started=1000.0, finished=1010.0), {}, {}),
    "lost": (job(state="lost", started=1000.0, finished=1010.0), {"state": "lost", "error": ""}, {}),
    "lost_error": (job(state="lost", started=1000.0, finished=4600.0), {"state": "lost", "error": "kernel died"}, {}),
    "no_purpose": (job(state="done", purpose="", started=1000.0, finished=90000.0), {"state": "done"}, {}),
    "server_clock": (job(state="done", started=5.0, finished=6.0), {**STATUS, "started": 100.0, "finished": 7400.0}, {}),
    "clipped": (job(state="done", started=1000.0, finished=1005.0),
                {**STATUS, "output": "ü" * 40, "output_chars": 200, "figures": ["f1.png", "f2.png"]},
                {"downloaded": ["data.csv", "ä.txt"], "notes": ["Two figures were not shown.", "Another note."]}),
    "long_output": (job(state="done", started=1000.0, finished=1005.0),
                    {**STATUS, "output": "early\n" + "x" * 8100 + "\nthe last line  \n\n", "output_chars": 50000}, {}),
    "long_output_exact": (job(state="done", started=1000.0, finished=1005.0),
                          {**STATUS, "output": "y" * 8000, "output_chars": 8000}, {}),
    "blank_output": (job(state="done", started=1000.0, finished=1005.0), {**STATUS, "output": " \n\t", "output_chars": 3}, {}),
    "output_chars_missing": (job(state="done", started=1000.0, finished=1005.0), {**STATUS, "output": "abc\n", "output_chars": 0}, {}),
    "days": (job(state="done", started=0.0, finished=100000.0), {"state": "done"}, {}),
}


def generate() -> None:
    with tempfile.TemporaryDirectory() as tmp:
        jobs = load(Path(tmp))
        registry(jobs)
        FIXTURES.mkdir(parents=True, exist_ok=True)
        (FIXTURES / "jobs.json").write_bytes(jobs.JOBS_FILE.read_bytes())
        cases = {name: {"job": j, "status": s, "finish": f, "expected": jobs.report(j, s, f)}
                 for name, (j, s, f) in REPORT_CASES.items()}
        (FIXTURES / "reports.json").write_text(json.dumps(cases, indent=2, ensure_ascii=False, sort_keys=True) + "\n", encoding="utf-8")
        # info() of the finished jobs of conv-1 (no running one: its age would depend on the clock)
        j = jobs.Jobs(lambda: None)
        j.jobs = [x for x in j.jobs if x["state"] not in jobs.ACTIVE]
        info = {"conv-1": j.info("conv-1"), "conv-2": j.info("conv-2"), "none": j.info("conv-x")}
        (FIXTURES / "info.json").write_text(json.dumps(info, indent=2, ensure_ascii=False) + "\n", encoding="utf-8")
    print("written to", FIXTURES)


def check(out: Path) -> None:
    jobs = load(out / "state")
    path = jobs.JOBS_FILE
    assert path.is_file(), f"{path} missing"
    assert stat.S_IMODE(path.stat().st_mode) == 0o600, "mode"
    assert not path.with_name(path.name + ".tmp").exists()
    assert path.read_text(encoding="utf-8").endswith("]\n")
    j = jobs.Jobs(lambda: None)
    by_id = {x["id"]: x for x in j.list()}
    assert sorted(by_id) == ["job-000001", "job-000002", "job-000003", "job-000004", "job-000005", "job-000006", "job-go-1"], sorted(by_id)
    # what the Go test did after reading the fixture
    one = by_id["job-000001"]
    assert one["state"] == "cancelling" and one["wake"] is False and one["problem"] == "slow server", one
    assert by_id["job-000002"]["delivered"] is True and by_id["job-000002"]["finished"] == 4102444800.0
    assert by_id["job-000004"]["delivered"] is True and by_id["job-000004"]["notified"] is True
    assert by_id["job-000005"]["stopped"] is True and by_id["job-000005"]["wake"] is False
    assert by_id["job-000006"]["future"] == {"nested": [1, 2.5, None, True, "ü"]}, "unknown key lost"
    new = by_id["job-go-1"]
    assert new["state"] == "running" and new["wake"] is True and new["finished"] is None and new["delivered"] is False
    assert new["purpose"] == "Written by Go – ü" and new["notebook_url"].endswith(".ipynb")
    assert [x["id"] for x in j.undelivered("conv-1")] == ["job-000005", "job-000006"], j.undelivered("conv-1")
    # the same info text from the same file
    j.jobs = [x for x in j.jobs if x["state"] not in jobs.ACTIVE]
    assert j.info("conv-1") == (out / "info.txt").read_text(encoding="utf-8"), "info() differs"
    # Python goes on with the file Go wrote
    again = jobs.Jobs(lambda: None)
    assert again.update("job-000006", delivered=True) and again.cancel("job-go-1")
    assert [x["id"] for x in jobs.Jobs(lambda: None).list()][0] == "job-000001"
    print("jobs: OK (Python reads and handles what Go wrote)")


def main(argv: list[str]) -> int:
    if len(argv) == 3 and argv[1] == "--check":
        check(Path(argv[2]))
    elif len(argv) == 1:
        generate()
    else:
        print(__doc__)
        return 2
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
