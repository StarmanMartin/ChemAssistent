#!/usr/bin/env python
"""Writes agent_client/cases.json: inputs and the outputs of agent.py's pure
message/usage/model helpers, for go/internal/agent's compat test.

Dev tooling, not part of the app: run it with the repo's venv Python,
  .venv/bin/python go/testdata/compat/make_agent_client.py
It uses temporary XDG dirs and no network."""
import copy
import io
import json
import os
import sys
import tempfile
from pathlib import Path
from types import SimpleNamespace

PYTHON = Path(__file__).resolve().parent / "python"
TMP = tempfile.mkdtemp()
for name in ("XDG_CONFIG_HOME", "XDG_STATE_HOME", "XDG_DATA_HOME", "XDG_RUNTIME_DIR"):
    os.environ[name] = str(Path(TMP, name.lower()))
    Path(os.environ[name]).mkdir(parents=True)
sys.path.insert(0, str(PYTHON))
import agent  # noqa: E402

SRC = {"path": "/a/x.pdf", "page": 3, "region": "top"}
IMG = {"type": "image_url", "image_url": {"url": "data:image/png;base64,AAAA"}, "_source": SRC}
IMG2 = {"type": "image_url", "image_url": {"url": "data:image/png;base64,BBBB"},
        "_source": {"path": "/a/s.png", "page": None, "region": None}}


def msgs():
    return [
        {"role": "system", "content": "sys"},
        {"role": "user", "content": "hello"},
        {"role": "user", "content": [{"type": "text", "text": agent.IMAGES_NOTE},
                                     {"type": "text", "text": "The image of page 3 of /a/x.pdf (top):"}, copy.deepcopy(IMG),
                                     {"type": "text", "text": ""}, {"type": "text"}, "odd", copy.deepcopy(IMG2)]},
        {"role": "assistant", "content": None, "tool_calls": [{"id": "c1", "type": "function",
                                                                "function": {"name": "x", "arguments": "{}"}}]},
        {"role": "user", "content": [{"type": "text", "text": "only text"}, {"type": "text", "text": "two"}]},
        {"role": "user", "content": [copy.deepcopy(IMG2), copy.deepcopy(IMG)]},
    ]


def stub(messages, vision=None):
    return SimpleNamespace(messages=messages, vision=vision)


cases = {}
contents = ["text", None, 5, [{"type": "text", "text": "a"}, {"type": "image_url"}, {"type": "text", "text": "b"}],
            [{"type": "text", "text": None}, {"type": "text", "text": 0}], [], {}, "", "ü\nx"]
cases["message_text"] = [{"content": c, "out": agent.message_text(c)} for c in contents]
sources = [SRC, {"path": "/a/s.png"}, {"path": "/a/s.png", "page": 0, "region": "full"},
           {"path": "/b.pdf", "page": 12, "region": "quadrants"}, {}, {"path": "p", "page": "2", "region": ""}]
cases["image_label"] = [{"source": s, "out": agent.image_label(s), "placeholder": agent.image_placeholder(s),
                         "placeholder_why": agent.image_placeholder(s, "this model cannot see images")} for s in sources]
m = msgs()
cases["has_images"] = [{"messages": msgs(), "out": agent.has_images(msgs())},
                       {"messages": msgs()[:2], "out": agent.has_images(msgs()[:2])}]
cases["without_images"] = [{"messages": msgs(), "why": "", "out": agent.without_images(msgs())},
                           {"messages": msgs(), "why": "this model cannot see images",
                            "out": agent.without_images(msgs(), "this model cannot see images")}]
cases["request_messages"] = {"messages": msgs(), "out": agent.Agent.request_messages(stub(msgs()))}
prune = []
for vision in (None, True, False):
    many = msgs() + [{"role": "user", "content": [copy.deepcopy(IMG) for _ in range(5)]}]
    inp = copy.deepcopy(many)
    s = stub(many, vision)
    agent.Agent._prune_images(s)
    prune.append({"messages": inp, "vision": vision, "out": many})
cases["prune_images"] = prune
cases["image_refusal"] = [{"text": t, "out": any(r in t.lower() for r in agent.IMAGE_REFUSALS)} for t in (
    "x: HTTP 400: model is not a multimodal model", "HTTP 500: boom", "Image Input not allowed", "vision is not supported")]

usages = [None, {}, {"prompt_tokens": 10, "completion_tokens": 5,
                     "prompt_tokens_details": {"cached_tokens": 4}, "completion_tokens_details": {"reasoning_tokens": 2},
                     "cost": 0.0012345678},
          {"prompt_tokens": 7, "completion_tokens": 1, "cost": 0.5, "prompt_tokens_details": None},
          {"prompt_tokens": 3, "completion_tokens": 3, "cost": 2}]
secs = [0.12345, 2.0005, 0, 1.2, 3]
entries = [agent.usage_entry("m", sec, u) for sec, u in zip(secs, usages)]
cases["usage_entry"] = [{"model": "m", "seconds": sec, "usage": u, "out": e} for sec, u, e in zip(secs, usages, entries)]
cases["usage_total"] = [{"entries": entries[:k], "out": agent.usage_total(entries[:k])} for k in range(len(entries) + 1)]

payloads = [
    {"data": [{"id": "b"}, {"id": "a", "info": {"meta": {"capabilities": {"vision": True}}}},
              {"id": "models/gemini", "info": {"meta": {"capabilities": {"vision": False}}}},
              {"id": "hidden", "info": {"meta": {"hidden": True}}},
              {"id": "novision", "info": {"meta": {"capabilities": {"vision": "yes"}}}},
              {"id": ""}, {"nope": 1}, "str", {"id": "meta-null", "info": {"meta": None}},
              {"id": "caps-list", "info": {"meta": {"capabilities": []}}}]},
    {"data": []}, {"data": "x"}, [], {"object": "list"}]


class Resp(io.BytesIO):
    def __enter__(self):
        return self

    def __exit__(self, *a):
        return False


models = []
for p in payloads:
    orig = agent._request
    agent._request = lambda config, path, body=None, p=p: Resp(json.dumps(p).encode())
    try:
        models.append({"payload": p, "out": agent.model_infos(SimpleNamespace(ai_url="http://x"))})
    finally:
        agent._request = orig
cases["model_infos"] = models

sequences = [
    [{"index": 0, "id": "c1", "type": "function", "function": {"name": "exe", "arguments": ""}},
     {"index": 0, "function": {"name": "cute", "arguments": ""}},
     {"index": 0, "function": {"name": "", "arguments": "{\"a\""}},
     {"index": 0, "function": {"arguments": ": 1}"}},
     {"index": 1, "id": "c2", "function": {"name": "y", "arguments": {"k": [1, 2]}},
      "extra_content": {"google": {"thought_signature": "sig"}}}],
    [{"id": "w1", "function": {"name": "a", "arguments": "{}"}}, {"id": "w2", "function": {"name": "b", "arguments": "{}"}},
     {"id": "w1", "function": {"arguments": ""}}, {"function": {"arguments": "x"}}],
    [{"function": {"name": "n", "arguments": "1"}}, {"function": {"arguments": "2"}}],
    [{"index": 2, "id": "z", "function": {"name": "q"}}, {"function": {"arguments": "tail"}}],
]
merge = []
for seq in sequences:
    calls = {}
    for delta in seq:
        agent.Agent._merge_call(calls, copy.deepcopy(delta))
    merge.append({"deltas": seq, "out": [calls[i] for i in sorted(calls)]})
cases["merge_call"] = merge

out = Path(__file__).parent / "agent_client" / "cases.json"
out.parent.mkdir(exist_ok=True)
out.write_text(json.dumps(cases, indent=1, sort_keys=True, ensure_ascii=False) + "\n", encoding="utf-8")
print("wrote", out)
