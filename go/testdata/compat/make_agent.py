"""Compatibility fixtures for go/internal/tools and go/internal/prompts (dev tooling, never run by the app or by Go).

    .venv/bin/python go/testdata/compat/make_agent.py            # (re)write the fake workspace and the fixtures
    .venv/bin/python go/testdata/compat/make_agent.py --prompt ID  # print the Python system prompt of a case
    .venv/bin/python go/testdata/compat/make_agent.py --go-texts   # print prompts/texts.go (the prompt texts as Go strings)

Everything lands in go/testdata/compat/agent/:

    workspace/ workspace_branch/ workspace_bare/   fake workspaces (CHEMOTION_API.md, tag/branch file, skills)
    skills/                                         the app's own skills (SKILLS_DIR)
    attachments/                                    what a user could attach (PDFs, folders, a binary, odd text files)
    history/                                        a saved conversation (HISTORY_DIR)
    prompts.json                                    system_prompt() for every flag combination (sha256, full text for some)
    tools.json                                      build_tools() for every combination (+ the unique tool specs by sha256)
    filetools.json                                  read_file / grep / list_files / view_page answers (errors included)
    misc.json                                       tool_summary, clip, describe_attachment, mcp_command, mcp_server_entry

Machine-dependent paths: every absolute path below go/testdata/compat/agent (resolved) is written as `@AGENT@`
(inputs too); the Go tests replace `@AGENT@` by the real directory in the inputs and the real directory by
`@AGENT@` in their outputs (on Windows also `\\` by `/`). JSON is compared as
json.dumps(sort_keys=True, separators=(",", ":"), ensure_ascii=False).

Python runs with a throwaway XDG state/config dir and the module constants WORKSPACE_DIR, SKILLS_DIR and
HISTORY_DIR pointing into the fake tree; nothing of the user's is touched.
"""
from __future__ import annotations

import hashlib
import json
import os
import shutil
import sys
import tempfile
from pathlib import Path

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[2]
AGENT = (HERE / "agent").resolve()
PLACE = "@AGENT@"

TMP = tempfile.mkdtemp(prefix="make-agent-")
os.environ["XDG_STATE_HOME"] = str(Path(TMP) / "state")
os.environ["XDG_CONFIG_HOME"] = str(Path(TMP) / "config")
os.environ["XDG_RUNTIME_DIR"] = TMP
sys.path.insert(0, str(ROOT))
sys.path.insert(0, str(ROOT / "tests"))

import agent  # noqa: E402
import documents  # noqa: E402
import history  # noqa: E402
import lessons  # noqa: E402
import workspace  # noqa: E402
from pdf_maker import make_pdf  # noqa: E402

WS = AGENT / "workspace"
WS_BRANCH = AGENT / "workspace_branch"
WS_BARE = AGENT / "workspace_bare"
SKILLS = AGENT / "skills"
ATT = AGENT / "attachments"
HIST = AGENT / "history"
EXCH = AGENT / "exchange" / "conv-1"
WORKSPACES = {"full": WS, "branch": WS_BRANCH, "bare": WS_BARE}

agent.SKILLS_DIR = SKILLS
workspace.SKILLS_DIR = SKILLS
history.HISTORY_DIR = HIST


def put(path: Path, content: str | bytes) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_bytes(content if isinstance(content, bytes) else content.encode("utf-8"))


def png_bytes(width: int, height: int) -> bytes:
    import struct
    import zlib

    def chunk(kind: bytes, data: bytes) -> bytes:
        return struct.pack(">I", len(data)) + kind + data + struct.pack(">I", zlib.crc32(kind + data))

    rows = b"".join(b"\0" + bytes((x * 40) % 256 for x in range(width)) * 3 for _ in range(height))
    return (b"\x89PNG\r\n\x1a\n" + chunk(b"IHDR", struct.pack(">IIBBBBB", width, height, 8, 2, 0, 0, 0))
            + chunk(b"IDAT", zlib.compress(rows)) + chunk(b"IEND", b""))


def build_tree() -> None:
    for name in ("workspace", "workspace_branch", "workspace_bare", "skills", "attachments", "history"):
        shutil.rmtree(AGENT / name, ignore_errors=True)
    # --- the fake workspaces
    api = "# Fake API reference\n\n" + "".join(f"## Method {i}\n`sample.method_{i}()` does thing {i}.\n\n" for i in range(1, 8))
    for base in (WS, WS_BRANCH, WS_BARE):
        put(base / "CHEMOTION_API.md", api)
    put(WS / "chemotionapi.tag", "v401.1.1\n")
    put(WS_BRANCH / "chemotionapi.branch", "version-3\n")
    put(WS_BRANCH / "chemotionapi.tag", "v312.0.1\n")  # the branch wins
    put(WS / "big.txt", "".join(f"line {i:03d} sample " + "x" * 100 + " ä\n" for i in range(1, 451)))
    put(WS / "longline.txt", "  needle " + "y" * 400 + "  \nshort\n")
    put(WS / "chemotionapi" / "chemotion_api" / "sample.py",
        "class Sample:\n    def save(self):\n        \"\"\"Save the sample.\"\"\"\n\n    def Delete(self):\n        pass\n")
    put(WS / "chemotionapi" / "chemotion_api" / "sub" / "notes.md", "# Notes\nsave twice\n")
    put(WS / "chemotionapi" / "README.md", "Readme about sample\n")
    put(WS / "node_modules" / "skipme.txt", "sample in a skipped dir\n")
    put(WS / "chemotionapi" / "skills" / "alpha-skill" / "SKILL.md",
        "---\nname: alpha-skill\ndescription: Alpha: how to do alpha things (äöü)\n---\n\n# Alpha\nSee references/api.md\n")
    put(WS / "chemotionapi" / "skills" / "alpha-skill" / "references" / "api.md", "alpha api\nsample save\n")
    put(WS / "chemotionapi" / "skills" / "alpha-skill" / "references" / "only-alpha.md", "only in alpha\n")
    put(WS / "chemotionapi" / "skills" / "beta-skill" / "SKILL.md",
        "---\nname: beta-skill\n  indented : ignored\n---\nBeta text\n")
    put(WS / "chemotionapi" / "skills" / "beta-skill" / "references" / "api.md", "beta api\n")
    put(WS / "chemotionapi" / "skills" / "plain-skill" / "SKILL.md", "No front matter here.\n")
    put(WS / "chemotionapi" / "skills" / "crlf-skill" / "SKILL.md",
        "---\r\nname: crlf-skill\r\ndescription:   CRLF description  \r\n---\r\ntext\r\n")
    put(WS / "chemotionapi" / "skills" / "not-a-skill" / "README.md", "no SKILL.md\n")
    put(SKILLS / "calc-skill" / "SKILL.md", "---\nname: calc-skill\ndescription: Calculations in JupyterLab\n---\n# Calc\n")
    put(SKILLS / "calc-skill" / "references" / "calc.md", "calc recipes\nsample xtb\n")
    put(SKILLS / "calc-skill" / "references" / "api.md", "calc api\n")
    put(SKILLS / "named-skill" / "SKILL.md", "---\nname: named-skill\n---\nbody\n")
    # --- attachments
    put(ATT / "paper.pdf", make_pdf(["Scheme 1: regio isomers\nSecond line (with) parens", "", "Table 2 results\nsample 3b"]))
    put(ATT / "notes.txt", "first line\nsecond line with Sample\n\nlast")
    put(ATT / "data.bin", b"\x00\x01\x02binary data\xff" * 10)
    put(ATT / "image.png", png_bytes(4, 3))
    put(ATT / "empty.txt", "")
    put(ATT / "latin1.txt", b"caf\xe9 ok\nbroken \xe2\x82 end\nlone \xff byte\nsample\n")
    put(ATT / "crlf.txt", b"one\r\ntwo\rthree\nfour sample\r\n")
    put(ATT / "unicode.txt", "a b\x0cc\x1dd\u0085e f\x0bg sample\n".encode("utf-8"))
    put(ATT / "papers" / "a.pdf", make_pdf(["Paper A\nSample alpha", "Scheme on page two"]))
    put(ATT / "papers" / "b.txt", "b text sample\n")
    put(ATT / "papers" / "sub" / "c.md", "# c\nsample in c\n")
    put(ATT / "papers" / "sub" / "d.md", "d\n")
    put(ATT / "papers" / ".hidden.txt", "hidden sample\n")
    for number in range(1, 53):
        put(ATT / "manypdfs" / f"p{number:02d}.pdf", make_pdf([f"Paper {number} sample"]))
    for number in range(305):
        put(ATT / "many" / f"f{number:03d}.txt", "")
    put(ATT / "odd" / "node_modules" / "x.txt", "sample\n")
    put(ATT / "odd" / "__pycache__" / "y.txt", "sample\n")
    put(ATT / "odd" / "visible.txt", "sample\n")
    put(ATT / "odd" / "sub.d" / "z.txt", "sample\n")
    put(ATT / "odd" / "sub" / "z.txt", "sample\n")
    # --- history
    put(HIST / "20260101-000000-abc123.json", json.dumps({"title": "an earlier chat", "messages": []}, indent=2) + "\n")
    # Git on Windows must not touch line ends.
    put(AGENT / ".gitattributes", "* -text\n")
    # The repo's .gitignore ignores every directory named workspace/.
    put(AGENT / ".gitignore", "!workspace/\n")


# --- helpers ---------------------------------------------------------------------
def expand(text):
    return text.replace(PLACE, str(AGENT)) if isinstance(text, str) else text


def expand_deep(value):
    if isinstance(value, dict):
        return {key: expand_deep(item) for key, item in value.items()}
    if isinstance(value, list):
        return [expand_deep(item) for item in value]
    return expand(value)


def norm(value):
    """The output with machine-dependent paths replaced by the placeholder."""
    if isinstance(value, str):
        return value.replace(str(AGENT), PLACE)
    if isinstance(value, list):
        return [norm(item) for item in value]
    if isinstance(value, dict):
        return {key: norm(item) for key, item in value.items()}
    return value


def dumps(value) -> str:
    return json.dumps(value, sort_keys=True, separators=(",", ":"), ensure_ascii=False)


def sha(text: str) -> str:
    return hashlib.sha256(text.encode("utf-8")).hexdigest()


def write_json(name: str, value) -> None:
    (AGENT / name).write_text(json.dumps(value, indent=1, ensure_ascii=False, sort_keys=True) + "\n", encoding="utf-8")


# --- prompts ---------------------------------------------------------------------
LESSONS_PRESENT = ("Own head {with braces} ä\n\n## sample-save-order\n*2026-01-02 · chemotion_api · chemotionapi abc1234*\n\n"
                   "Call save() before attach(). {x} %s\n\n## rdkit-import\n*2026-01-03 · package*\n\nImport Chem from rdkit.\n")
LESSONS_TOOLONG = "".join(f"## k{i:03d}\n*2026-01-02 · app*\n\nlesson body number {i} ä{{}}\n\n" for i in range(1, 120))
LESSON_VARIANTS = {"none": None, "present": LESSONS_PRESENT, "toolong": LESSONS_TOOLONG}


def prompt_cases():
    cases = []
    for ws in ("full", "branch", "bare"):
        for jupyter in (False, True):
            for developer in (False, True):
                for hist in (False, True):
                    for headless in (False, True):
                        cases.append(dict(workspace=ws, jupyter=jupyter, developer=developer, history=hist,
                                          headless=headless, lessons="none"))
    for jupyter in (False, True):
        for developer in (False, True):
            for hist in (False, True):
                for headless in (False, True):
                    cases.append(dict(workspace="full", jupyter=jupyter, developer=developer, history=hist,
                                      headless=headless, lessons="present"))
    for jupyter in (False, True):
        for headless in (False, True):
            cases.append(dict(workspace="full", jupyter=jupyter, developer=False, history=False,
                              headless=headless, lessons="toolong"))
    for case in cases:
        case["id"] = "-".join([case["workspace"], "jup" if case["jupyter"] else "nojup", "dev" if case["developer"] else "nodev",
                               "hist" if case["history"] else "nohist", "headless" if case["headless"] else "app", case["lessons"]])
    return cases


def run_prompt(case) -> str:
    text = LESSON_VARIANTS[case["lessons"]]
    if text is None:
        lessons.LESSONS_FILE.unlink(missing_ok=True)
    else:
        lessons.LESSONS_FILE.parent.mkdir(parents=True, exist_ok=True)
        lessons.LESSONS_FILE.write_text(text, encoding="utf-8")
    return workspace.system_prompt(exchange=EXCH if case["jupyter"] else None, developer=case["developer"],
                                   history=case["history"], headless=case["headless"],
                                   workspace=WORKSPACES[case["workspace"]])


FULL_TEXT_IDS = {
    "full-nojup-nodev-nohist-app-none", "full-jup-dev-hist-app-none", "full-jup-nodev-nohist-headless-none",
    "full-nojup-nodev-nohist-headless-none", "branch-nojup-dev-nohist-app-none", "bare-nojup-nodev-nohist-app-none",
    "full-jup-nodev-nohist-app-present", "full-nojup-nodev-nohist-headless-toolong",
}


def make_prompts() -> None:
    out = {"lessons": {name: text for name, text in LESSON_VARIANTS.items() if text is not None}, "cases": []}
    for case in prompt_cases():
        text = norm(run_prompt(case))
        entry = dict(case, sha256=sha(text), chars=len(text))
        if case["id"] in FULL_TEXT_IDS:
            entry["text"] = text
        out["cases"].append(entry)
    write_json("prompts.json", out)
    print("prompts:", len(out["cases"]), "cases")


# --- tools -----------------------------------------------------------------------
def make_tools() -> None:
    specs: dict[str, str] = {}

    def spec_hash(tool) -> str:
        text = dumps(tool)
        specs[sha(text)] = text
        return sha(text)

    cases = []
    for mode in ("off", "readonly", "always", "bogus"):
        for jupyter in (False, True):
            for developer in (False, True):
                for headless in (False, True):
                    for vision in (False, True):
                        tools = agent.build_tools(mode, jupyter, developer, headless, vision)
                        cases.append(dict(mode=mode, jupyter=jupyter, developer=developer, headless=headless, vision=vision,
                                          tools=[spec_hash(tool) for tool in tools],
                                          names=[tool["function"]["name"] for tool in tools]))
    singles = []
    for mode in ("off", "readonly", "always", "bogus"):
        for headless in (False, True):
            singles.append(dict(kind="execute_python", mode=mode, headless=headless, sha=spec_hash(agent.execute_python_tool(mode, headless))))
            singles.append(dict(kind="execute_jupyter", mode=mode, headless=headless, sha=spec_hash(agent.execute_jupyter_tool(mode, headless))))
        singles.append(dict(kind="start_jupyter_job", mode=mode, headless=False, sha=spec_hash(agent.start_jupyter_job_tool(mode))))
    for kind, tool in (("jupyter_jobs", agent.JUPYTER_JOBS_TOOL), ("save_lesson", agent.SAVE_LESSON_TOOL),
                       ("report_api_bug", agent.REPORT_API_BUG_TOOL), ("view_page", agent.VIEW_PAGE_TOOL)):
        singles.append(dict(kind=kind, mode="", headless=False, sha=spec_hash(tool)))
    for index, tool in enumerate(agent.READ_ONLY_TOOLS):
        singles.append(dict(kind="read_only", index=index, mode="", headless=False, sha=spec_hash(tool)))
    for index, tool in enumerate(agent.MCP_ADMIN_TOOLS):
        singles.append(dict(kind="mcp_admin", index=index, mode="", headless=False, sha=spec_hash(tool)))
    write_json("tools.json", {"specs": specs, "cases": cases, "singles": singles})
    print("tools:", len(cases), "build_tools cases,", len(singles), "single specs,", len(specs), "unique")


# --- file tools -------------------------------------------------------------------
def roots_for(name: str) -> list[Path]:
    base = [WS.resolve()]
    if name == "base":
        return base
    if name == "history":
        return agent.base_roots(True, WS)
    if name == "attach":
        return base + [ATT.resolve()]
    if name == "files":  # single attached files and folders, as the app attaches them
        return base + [(ATT / "paper.pdf").resolve(), (ATT / "papers").resolve(), (ATT / "notes.txt").resolve(),
                       (ATT / "data.bin").resolve(), (ATT / "image.png").resolve()]
    if name == "jupyter":
        return base + [EXCH.resolve(), SKILLS.resolve()]
    raise KeyError(name)


def call_python(tool: str, args: dict, roots: list[Path]):
    """agent.Agent._dispatch's read-only branches."""
    image = None
    try:
        if tool == "view_page":
            text, img, target = agent.view_page(str(args.get("path") or ""), roots, args.get("page"), args.get("region"),
                                                workspace=WS)
            image = {"mime": img.mime, "width": img.width, "height": img.height, "path": str(target),
                     "png": img.data[:8].hex() if img.mime == "image/png" else ""}
        elif tool == "read_file":
            text = agent.read_file(str(args.get("path") or ""), roots, args.get("offset") or 1,
                                   args.get("limit") or agent.MAX_READ_LINES, workspace=WS)
        elif tool == "grep":
            text = agent.grep(str(args.get("pattern") or ""), roots, args.get("path"), args.get("glob"), workspace=WS)
        else:
            text = agent.list_files(roots, args.get("path"), workspace=WS)
    except agent.AgentError as exc:
        text = f"Error: {exc}"
    except (OSError, TypeError, ValueError) as exc:
        text = f"Error: {exc}"
    return text, image


FILE_CASES = [
    # read_file
    ("read_file", "base", {"path": "CHEMOTION_API.md"}),
    ("read_file", "base", {"path": "/CHEMOTION_API.md"}),
    ("read_file", "base", {"path": "\\CHEMOTION_API.md"}),
    ("read_file", "base", {"path": "  CHEMOTION_API.md  "}),
    ("read_file", "base", {"path": "./CHEMOTION_API.md", "offset": 3, "limit": 4}),
    ("read_file", "base", {"path": "big.txt"}),
    ("read_file", "base", {"path": "big.txt", "offset": 395, "limit": 100}),
    ("read_file", "base", {"path": "big.txt", "offset": 440, "limit": 1000}),
    ("read_file", "base", {"path": "big.txt", "offset": 449, "limit": 5}),
    ("read_file", "base", {"path": "big.txt", "offset": 450, "limit": 5}),
    ("read_file", "base", {"path": "big.txt", "offset": 1000}),
    ("read_file", "base", {"path": "big.txt", "offset": 0, "limit": 2}),
    ("read_file", "base", {"path": "big.txt", "offset": -5, "limit": 2}),
    ("read_file", "base", {"path": "big.txt", "offset": 5, "limit": -3}),
    ("read_file", "base", {"path": "big.txt", "offset": "7", "limit": "2"}),
    ("read_file", "base", {"path": "big.txt", "offset": 2.9, "limit": 2.0}),
    ("read_file", "base", {"path": "big.txt", "offset": "abc"}),
    ("read_file", "base", {"path": "big.txt", "offset": [1]}),
    ("read_file", "base", {"path": "big.txt", "limit": 1, "offset": True}),
    ("read_file", "base", {"path": "longline.txt"}),
    ("read_file", "base", {"path": "chemotionapi"}),
    ("read_file", "base", {"path": "chemotionapi/skills/alpha-skill/SKILL.md"}),
    ("read_file", "base", {"path": "references/api.md"}),
    ("read_file", "base", {"path": "references/only-alpha.md"}),
    ("read_file", "base", {"path": "SKILL.md"}),
    ("read_file", "base", {"path": "references/calc.md"}),
    ("read_file", "jupyter", {"path": "references/calc.md"}),
    ("read_file", "jupyter", {"path": "references/api.md"}),
    ("read_file", "jupyter", {"path": "SKILL.md", "limit": 2}),
    ("read_file", "jupyter", {"path": f"{PLACE}/skills/calc-skill/SKILL.md"}),
    ("read_file", "base", {"path": f"{PLACE}/skills/calc-skill/SKILL.md"}),
    ("read_file", "base", {"path": "nope.txt"}),
    ("read_file", "base", {"path": "../outside.txt"}),
    ("read_file", "base", {"path": "chemotionapi/../../outside.txt"}),
    ("read_file", "base", {"path": "/etc/passwd"}),
    ("read_file", "base", {"path": f"{PLACE}/attachments/notes.txt"}),
    ("read_file", "attach", {"path": f"{PLACE}/attachments/notes.txt"}),
    ("read_file", "attach", {"path": f"{PLACE}/attachments/missing.txt"}),
    ("read_file", "attach", {"path": f"{PLACE}/attachments"}),
    ("read_file", "files", {"path": f"{PLACE}/attachments/notes.txt"}),
    ("read_file", "files", {"path": f"{PLACE}/attachments/crlf.txt"}),
    ("read_file", "files", {"path": f"{PLACE}/attachments/papers/b.txt"}),
    ("read_file", "attach", {"path": f"{PLACE}/attachments/data.bin"}),
    ("read_file", "attach", {"path": f"{PLACE}/attachments/image.png"}),
    ("read_file", "attach", {"path": f"{PLACE}/attachments/empty.txt"}),
    ("read_file", "attach", {"path": f"{PLACE}/attachments/latin1.txt"}),
    ("read_file", "attach", {"path": f"{PLACE}/attachments/crlf.txt"}),
    ("read_file", "attach", {"path": f"{PLACE}/attachments/unicode.txt"}),
    ("read_file", "attach", {"path": f"{PLACE}/attachments/paper.pdf"}),
    ("read_file", "attach", {"path": f"{PLACE}/attachments/paper.pdf", "offset": 4, "limit": 3}),
    ("read_file", "files", {"path": f"{PLACE}/attachments/papers/a.pdf"}),
    ("read_file", "history", {"path": f"{PLACE}/history/20260101-000000-abc123.json", "limit": 3}),
    ("read_file", "base", {"path": f"{PLACE}/history/20260101-000000-abc123.json"}),
    ("read_file", "base", {}),
    ("read_file", "base", {"path": None}),
    ("read_file", "base", {"path": ""}),
    # grep
    ("grep", "base", {"pattern": "sample"}),
    ("grep", "base", {"pattern": "SAMPLE", "glob": "*.md"}),
    ("grep", "base", {"pattern": "sample", "glob": "*.py"}),
    ("grep", "base", {"pattern": "save", "path": "chemotionapi/chemotion_api"}),
    ("grep", "base", {"pattern": "save", "path": "chemotionapi/chemotion_api/sample.py"}),
    ("grep", "base", {"pattern": "save", "path": "chemotionapi", "glob": "sub/*.md"}),
    ("grep", "base", {"pattern": "^class\\s+\\w+", "path": "chemotionapi/chemotion_api"}),
    ("grep", "base", {"pattern": "zzzz-not-there"}),
    ("grep", "base", {"pattern": "line \\d+ sample", "path": "big.txt"}),
    ("grep", "base", {"pattern": "needle", "path": "longline.txt"}),
    ("grep", "base", {"pattern": "(unclosed"}),
    ("grep", "base", {"pattern": "[a-"}),
    ("grep", "base", {"pattern": ""}),
    ("grep", "base", {"pattern": "sample", "path": "nope"}),
    ("grep", "base", {"pattern": "sample", "path": "/etc"}),
    ("grep", "base", {"pattern": "sample", "path": "references"}),
    ("grep", "jupyter", {"pattern": "sample", "path": "references"}),
    ("grep", "jupyter", {"pattern": "api", "path": "references"}),
    ("grep", "jupyter", {"pattern": "sample", "path": f"{PLACE}/skills"}),
    ("grep", "attach", {"pattern": "sample", "path": f"{PLACE}/attachments/papers"}),
    ("grep", "attach", {"pattern": "sample", "path": f"{PLACE}/attachments/papers", "glob": "*.pdf"}),
    ("grep", "attach", {"pattern": "scheme|table", "path": f"{PLACE}/attachments/paper.pdf"}),
    ("grep", "attach", {"pattern": "page", "path": f"{PLACE}/attachments/paper.pdf"}),
    ("grep", "attach", {"pattern": "sample", "path": f"{PLACE}/attachments/manypdfs"}),
    ("grep", "attach", {"pattern": "sample", "path": f"{PLACE}/attachments/odd"}),
    ("grep", "attach", {"pattern": "sample", "path": f"{PLACE}/attachments/odd", "glob": "z.txt"}),
    ("grep", "attach", {"pattern": "sample", "path": f"{PLACE}/attachments/odd", "glob": "*.d"}),
    ("grep", "attach", {"pattern": "sample", "path": f"{PLACE}/attachments/papers", "glob": ".h*"}),
    ("grep", "attach", {"pattern": "sample", "path": f"{PLACE}/attachments/crlf.txt"}),
    ("grep", "attach", {"pattern": "sample", "path": f"{PLACE}/attachments/unicode.txt"}),
    ("grep", "attach", {"pattern": "sample", "path": f"{PLACE}/attachments/latin1.txt"}),
    ("grep", "attach", {"pattern": "sample", "path": f"{PLACE}/attachments/data.bin"}),
    ("grep", "attach", {"pattern": "sample", "path": f"{PLACE}/attachments/many"}),
    ("grep", "history", {"pattern": "^\\s*\"title\":", "path": f"{PLACE}/history"}),
    ("grep", "base", {"pattern": "sample", "glob": "**/*.md"}),
    ("grep", "base", {"pattern": "sample", "glob": "[ab]*.txt"}),
    ("grep", "base", {"pattern": "sample", "glob": "?ig.txt"}),
    # list_files
    ("list_files", "base", {}),
    ("list_files", "base", {"path": "."}),
    ("list_files", "base", {"path": ""}),
    ("list_files", "base", {"path": "/"}),
    ("list_files", "base", {"path": "chemotionapi"}),
    ("list_files", "base", {"path": "chemotionapi/skills"}),
    ("list_files", "base", {"path": "chemotionapi/skills/alpha-skill"}),
    ("list_files", "base", {"path": "skills"}),
    ("list_files", "base", {"path": "alpha-skill"}),
    ("list_files", "base", {"path": "references"}),
    ("list_files", "jupyter", {"path": "references"}),
    ("list_files", "jupyter", {"path": "calc-skill"}),
    ("list_files", "base", {"path": "big.txt"}),
    ("list_files", "base", {"path": "nope"}),
    ("list_files", "base", {"path": "../"}),
    ("list_files", "attach", {"path": f"{PLACE}/attachments"}),
    ("list_files", "attach", {"path": f"{PLACE}/attachments/many"}),
    ("list_files", "attach", {"path": f"{PLACE}/attachments/odd"}),
    ("list_files", "attach", {"path": f"{PLACE}/attachments/papers"}),
    ("list_files", "attach", {"path": f"{PLACE}/attachments/notes.txt"}),
    ("list_files", "files", {"path": f"{PLACE}/attachments/paper.pdf"}),
    ("list_files", "files", {"path": f"{PLACE}/attachments/papers"}),
    ("list_files", "files", {"path": f"{PLACE}/attachments"}),
    ("list_files", "history", {"path": f"{PLACE}/history"}),
    ("list_files", "base", {"path": f"{PLACE}/history"}),
    # view_page
    ("view_page", "attach", {"path": f"{PLACE}/attachments/paper.pdf", "page": 1}),
    ("view_page", "attach", {"path": f"{PLACE}/attachments/paper.pdf", "page": 1, "region": "full"}),
    ("view_page", "attach", {"path": f"{PLACE}/attachments/paper.pdf", "page": 1, "region": "top"}),
    ("view_page", "attach", {"path": f"{PLACE}/attachments/paper.pdf", "page": 3, "region": "bottom-right"}),
    ("view_page", "attach", {"path": f"{PLACE}/attachments/paper.pdf", "page": "2"}),
    ("view_page", "attach", {"path": f"{PLACE}/attachments/paper.pdf", "page": 2, "region": "left"}),
    ("view_page", "attach", {"path": f"{PLACE}/attachments/paper.pdf"}),
    ("view_page", "attach", {"path": f"{PLACE}/attachments/paper.pdf", "page": 0}),
    ("view_page", "attach", {"path": f"{PLACE}/attachments/paper.pdf", "page": 99}),
    ("view_page", "attach", {"path": f"{PLACE}/attachments/paper.pdf", "page": "x"}),
    ("view_page", "attach", {"path": f"{PLACE}/attachments/paper.pdf", "page": 1, "region": "middle"}),
    ("view_page", "files", {"path": f"{PLACE}/attachments/papers/a.pdf", "page": 2, "region": "top-left"}),
    ("view_page", "attach", {"path": f"{PLACE}/attachments/image.png"}),
    ("view_page", "attach", {"path": f"{PLACE}/attachments/image.png", "region": "full"}),
    ("view_page", "attach", {"path": f"{PLACE}/attachments/image.png", "page": 3}),
    ("view_page", "attach", {"path": f"{PLACE}/attachments/notes.txt", "page": 1}),
    ("view_page", "attach", {"path": f"{PLACE}/attachments/papers"}),
    ("view_page", "attach", {"path": f"{PLACE}/attachments/missing.pdf", "page": 1}),
    ("view_page", "base", {"path": f"{PLACE}/attachments/paper.pdf", "page": 1}),
    ("view_page", "base", {"path": "CHEMOTION_API.md"}),
    ("view_page", "base", {}),
]


def make_filetools() -> None:
    cases = []
    for tool, roots, args in FILE_CASES:
        real_args = expand_deep(args)
        text, image = call_python(tool, real_args, roots_for(roots))
        case = dict(tool=tool, roots=roots, args=args, text=norm(text))
        if image is not None:
            case["image"] = norm(image)
        if text.startswith("Error: Invalid regular expression"):
            case["prefix_only"] = "Error: Invalid regular expression: "
        cases.append(case)
    write_json("filetools.json", {"cases": cases})
    errors = sum(1 for case in cases if case["text"].startswith("Error"))
    print("filetools:", len(cases), "cases,", errors, "errors")


# --- misc -------------------------------------------------------------------------
SUMMARY_CASES = [
    ("read_file", {"path": "a.md"}), ("read_file", {}), ("read_file", {"path": 5}), ("read_file", {"path": True}),
    ("grep", {"pattern": "x"}), ("grep", {"pattern": "x", "path": "sub"}), ("grep", {"pattern": None, "path": ""}),
    ("grep", {"pattern": 1.5, "path": "a"}),
    ("view_page", {"path": "/a/b/paper.pdf", "page": 3}), ("view_page", {"path": "/a/b/paper.pdf", "page": 3, "region": "top"}),
    ("view_page", {"path": "/a/b/paper.pdf", "region": "full"}), ("view_page", {"path": "/a/b/s.png"}),
    ("view_page", {"path": "/a/b/"}), ("view_page", {"path": ""}), ("view_page", {}), ("view_page", {"path": "/"}),
    ("view_page", {"path": "rel/./x.pdf", "page": 0}), ("view_page", {"path": ".", "page": "2"}),
    ("view_page", {"path": "a//b///c.pdf", "page": 1, "region": ""}),
    ("jupyter_jobs", {}), ("save_lesson", {"key": "k"}), ("save_lesson", {"key": "k", "remove": True}),
    ("save_lesson", {"key": "k", "remove": False}), ("report_api_bug", {"title": "T ä"}), ("report_api_bug", {}),
    ("list_mcp_servers", {}), ("add_mcp_server", {"name": "fs"}), ("remove_mcp_server", {"name": "fs"}),
    ("add_mcp_server", {}), ("mcp__fs__read", {}), ("mcp__fs__a__b", {}), ("mcp__fs", {}), ("mcp__", {}),
    ("list_files", {}), ("list_files", {"path": "sub"}), ("list_files", {"path": ""}), ("list_files", {"path": 0}),
    ("something_else", {"path": "x"}),
]
CLIP_CASES = [("", None), ("abc", None), ("abc", 3), ("abcd", 3), ("äöüß", 2), ("x" * 20000, None), ("x" * 20001, None),
              ("y" * 10 + "\n", 5), ("a😀b", 2), ("abc", 0), ("abc", 10)]
MCP_COMMAND_CASES = ["/mcp", "/MCP list", "  /mcp", "\t\n/mcp x", "/mcps", "/mcp-foo", "/mcp_x", "/mcp.", "/mcp?", "/mcpä",
                     "x /mcp", "", "/mc", "mcp", "/Mcp", " /mcp", "/mcp1", "/mcp x", "　/mcp", "/mcṕ"]
MCP_ENTRY_CASES = [
    '{"name": "fs"}', '{"name": "fs", "command": "npx", "args": ["-y", "pkg", "/tmp"]}',
    '{"name": "x", "url": "https://h/mcp", "headers": {"Authorization": "Bearer t", "A": "b"}}',
    '{"name": "x", "command": "uvx", "env": {"Z": "1", "A": "2"}, "args": []}',
    '{"name": "ä", "command": "c", "env": {}, "url": "", "headers": null, "extra": 1}',
    '{"command": "c", "name": "n", "args": ["q\\"uote", "tab\\t", "nl\\n", "ü", "\\u0001", "\\u2028", "</>"]}',
    '{"name": "n", "args": [1, 2.5, true, null, {"b": 1, "a": [1, {"c": []}]}]}',
    '{"name": "n", "args": [1.0, 1e3, 1E-7, 0.1, 100000000000000000000, 1e16, 123456789012345678.0, -0.0]}',
    '{}', '{"name": ""}', '{"name": "n", "env": {"B": "1", "A": "2", "B": "3"}}',
    '{"name": "n", "headers": {"k": {"z": 1, "y": 2}}}',
]
# Where the Go side may also use the map-based MCPServerEntry (nested objects there are sorted by key).
MAP_OK = {0, 1, 4, 5, 7, 8, 9}
ATTACH_CASES = ["paper.pdf", "papers", "many", "notes.txt", "data.bin", "image.png", "latin1.txt", "empty.txt",
                "papers/a.pdf", "odd"]


def make_misc() -> None:
    summaries = [dict(name=name, args=args, text=agent.tool_summary(name, args)) for name, args in SUMMARY_CASES]
    clips = []
    for text, limit in CLIP_CASES:
        clips.append(dict(text=text if len(text) < 50 else None, repeat=[text[:1], len(text)] if len(text) >= 50 else None,
                          limit=limit, out=agent.clip(text) if limit is None else agent.clip(text, limit)))
    commands = [dict(text=text, out=agent.mcp_command(text)) for text in MCP_COMMAND_CASES]
    entries = [dict(raw=raw, out=agent.mcp_server_entry(json.loads(raw)), map_ok=index in MAP_OK)
               for index, raw in enumerate(MCP_ENTRY_CASES)]
    indents = [dict(raw=raw, out=json.dumps(json.loads(raw), indent=2, ensure_ascii=False)) for raw in MCP_ENTRY_CASES]
    attachments = [dict(path=f"{PLACE}/attachments/{name}", out=norm(agent.describe_attachment(ATT / name))) for name in ATTACH_CASES]
    selection = [dict(texts=texts, out=workspace.selection_note(texts)) for texts in
                 ([], ["a"], ["sample X-1 \"N\" (sample id 3 in collection \"A/B\")", "second {b}"])]
    write_json("misc.json", {"summary": summaries, "clip": clips, "mcp_command": commands, "mcp_entry": entries,
                             "indent": indents, "attachments": attachments, "selection": selection,
                             "constants": {"ATTACHMENT_NOTE": agent.ATTACHMENT_NOTE, "STOPPED_NOTE": agent.STOPPED_NOTE,
                                           "RAN_TEXT": agent.RAN_TEXT, "FAILED_TEXT": agent.FAILED_TEXT,
                                           "LESSON_REMINDER": agent.LESSON_REMINDER, "SELECTION_NOTE": workspace.SELECTION_NOTE,
                                           "MAX_ANSWER_CHARS": agent.MAX_ANSWER_CHARS, "MAX_ROUNDS": agent.MAX_ROUNDS,
                                           "MAX_READ_LINES": agent.MAX_READ_LINES, "MAX_TOOL_CHARS": agent.MAX_TOOL_CHARS,
                                           "MAX_GREP_MATCHES": agent.MAX_GREP_MATCHES, "MAX_LIST_ENTRIES": agent.MAX_LIST_ENTRIES,
                                           "MAX_GREP_FILES": agent.MAX_GREP_FILES, "MAX_GREP_PDFS": agent.MAX_GREP_PDFS,
                                           "MAX_INLINE_IMAGES": agent.MAX_INLINE_IMAGES, "IMAGES_NOTE": agent.IMAGES_NOTE,
                                           "MCP_SERVER_KEYS": list(agent.MCP_SERVER_KEYS)}})
    print("misc:", len(summaries), "summaries,", len(clips), "clips,", len(commands), "mcp_command,", len(entries), "entries,",
          len(attachments), "attachments")


# --- the prompt texts as Go ---------------------------------------------------------
def go_string(name: str, text: str, doc: str) -> str:
    lines = text.split("\n")
    parts = []
    for index, line in enumerate(lines):
        last = index == len(lines) - 1
        if last and line == "":
            break
        parts.append(json.dumps(line + ("" if last else "\n"), ensure_ascii=False))
    body = " +\n\t".join(parts) if parts else '""'
    return f"// {doc}\nconst {name} = {body}\n"


def go_texts() -> str:
    items = [
        ("SystemPromptTemplate", workspace.SYSTEM_PROMPT, "SystemPromptTemplate is workspace.SYSTEM_PROMPT after its f-string: {intro}, {api_version}, {skills}, {running}, {answers}."),
        ("DesktopIntro", workspace.DESKTOP_TEXT["intro"], "DesktopIntro is DESKTOP_TEXT[\"intro\"]."),
        ("DesktopRunning", workspace.DESKTOP_TEXT["running"], "DesktopRunning is DESKTOP_TEXT[\"running\"]."),
        ("DesktopAnswers", workspace.DESKTOP_TEXT["answers"], "DesktopAnswers is DESKTOP_TEXT[\"answers\"]."),
        ("HeadlessIntro", workspace.HEADLESS_TEXT["intro"], "HeadlessIntro is HEADLESS_TEXT[\"intro\"]."),
        ("HeadlessRunning", workspace.HEADLESS_TEXT["running"], "HeadlessRunning is HEADLESS_TEXT[\"running\"]."),
        ("HeadlessAnswers", workspace.HEADLESS_TEXT["answers"], "HeadlessAnswers is HEADLESS_TEXT[\"answers\"]."),
        ("JupyterJobsText", workspace.JUPYTER_JOBS_TEXT, "JupyterJobsText is the background-job bullet of JupyterPrompt (not headless)."),
        ("HeadlessJupyterJobsText", workspace.HEADLESS_JUPYTER_JOBS_TEXT, "HeadlessJupyterJobsText is the same bullet for headless."),
        ("JupyterPromptTemplate", workspace.JUPYTER_PROMPT, "JupyterPromptTemplate has {exchange} and {jobs}."),
        ("NoJupyterPrompt", workspace.NO_JUPYTER_PROMPT, "NoJupyterPrompt is appended without JupyterLab."),
        ("DeveloperPromptTemplate", workspace.DEVELOPER_PROMPT, "DeveloperPromptTemplate has {api_version}."),
        ("HistoryPromptTemplate", workspace.HISTORY_PROMPT, "HistoryPromptTemplate has {history}."),
        ("MCPPrompt", workspace.MCP_PROMPT, "MCPPrompt explains MCP tools and the \"/mcp\" turns."),
        ("PapersPrompt", workspace.PAPERS_PROMPT, "PapersPrompt is always appended."),
        ("LessonsPrompt", workspace.LESSONS_PROMPT, "LessonsPrompt says when to save a lesson."),
        ("LessonsHeader", workspace.LESSONS_HEADER, "LessonsHeader precedes the lessons file."),
        ("SelectionNoteHead", workspace.SELECTION_NOTE, "SelectionNoteHead starts the Explorer selection note of a user message."),
    ]
    head = ("// The prompt texts, transcribed from workspace.py by go/testdata/compat/make_agent.py --go-texts (the\n"
            "// f-string/format placeholders stay as {name}). The compat tests (compat_test.go) compare the assembled\n"
            "// prompts with Python's byte for byte; when workspace.py changes, regenerate this file and the fixtures.\n\npackage prompts\n\n")
    return head + "\n".join(go_string(*item) for item in items)


def main(argv: list[str]) -> int:
    if len(argv) == 3 and argv[1] == "--prompt":
        case = next(case for case in prompt_cases() if case["id"] == argv[2])
        sys.stdout.write(norm(run_prompt(case)))
        return 0
    if argv[1:] == ["--go-texts"]:
        sys.stdout.write(go_texts())
        return 0
    if len(argv) != 1:
        print(__doc__)
        return 2
    build_tree()
    make_prompts()
    make_tools()
    make_filetools()
    make_misc()
    return 0


if __name__ == "__main__":
    try:
        code = main(sys.argv)
    finally:
        shutil.rmtree(TMP, ignore_errors=True)
    sys.exit(code)
