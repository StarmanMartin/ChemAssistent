"""Compatibility cases for go/internal/views (dev tooling, never run by the app or by Go).

    .venv/bin/python go/testdata/compat/make_views.py            # (re)write views/cases.json.gz
    VIEWS_FUZZ=40 .venv/bin/python go/testdata/compat/make_views.py /tmp/cases.json   # a stress run:
    VIEWS_CASES=/tmp/cases.json go test ./internal/views/ -run Compat                 # 40 times the mutations

Runs the Python element_views / element_types / element_generic functions on every fixture of
tests/fixtures/elements/, on the variants the Python tests construct, and on deterministic random
mutations of the fixtures (a value replaced by another type, a key dropped), and writes input and
Python's output as JSON (key order kept: Python's dicts keep their insertion order, the views depend
on it). Go's TestCompat* (internal/views/compat_test.go) runs the same call on `args` and compares the
canonical JSON of the result with `expect`. A call that raised in Python is written with
`"error": true`: Go must only not panic on it.

Case: {"name", "fn", "args": {...}, "expect": ..., "error"?: true}; fn is one of
view, adapter, sample_view, generic_view, image_refs, segments, analyses, preview, fmt_number,
delta_text, delta_markup, formula, text_formula, show_properties, unit_label, range,
row_label, well_position.
"""
from __future__ import annotations

import copy
import json
import random
import sys
from pathlib import Path

HERE = Path(__file__).resolve().parent
PYTHON = HERE / "python"  # frozen copy of the Python modules these generators use
FIXTURES = PYTHON / "fixtures" / "elements"
OUT = Path(sys.argv[1]) if len(sys.argv) > 1 else HERE / "views" / "cases.json.gz"
FUZZ = int(__import__("os").environ.get("VIEWS_FUZZ", "1"))  # a bigger multiplier of mutations for a local stress run
sys.path.insert(0, str(PYTHON))

import element_generic as eg  # noqa: E402
import element_types as et  # noqa: E402
import element_views as ev  # noqa: E402
import test_element_analyses as ta  # noqa: E402
import test_element_generic as tg  # noqa: E402

CASES: list[dict] = []
SCHEME = {"mime": "image/svg+xml", "data": "<svg>scheme</svg>"}
PNG = {"mime": "image/png", "data": "AAAA", "encoding": "base64"}
SVG = {"mime": "image/svg+xml", "data": "<svg/>"}


def load(name: str):
    return json.loads((FIXTURES / name).read_text(encoding="utf-8"))


def fill(size: int, mime: str = "image/svg+xml", prefix: str = "", suffix: str = "", **more) -> dict:
    """A big image the cases file only describes: {"$fill": size, ...} -> data = prefix + "x" * size + suffix."""
    return {"$fill": size, "mime": mime, "prefix": prefix, "suffix": suffix, **more}


def expand(value):
    if isinstance(value, dict) and "$fill" in value:
        image = {"mime": value["mime"], "data": value["prefix"] + "x" * value["$fill"] + value["suffix"]}
        if "encoding" in value:
            image["encoding"] = value["encoding"]
        return image
    if isinstance(value, dict):
        return {key: expand(item) for key, item in value.items()}
    if isinstance(value, list):
        return [expand(item) for item in value]
    return value


def case(name: str, fn: str, call, **args) -> None:
    """Run `call(**args)` (deep-copied) in Python and record input and output."""
    entry = {"name": name, "fn": fn, "args": copy.deepcopy(args)}
    try:
        entry["expect"] = json.loads(json.dumps(call(**expand(copy.deepcopy(args)))))
    except Exception as error:  # noqa: BLE001 - Python's own failure: Go must only not panic
        entry["error"] = True
        entry["expect"] = f"{type(error).__name__}"
    CASES.append(entry)


# -- the callables ---------------------------------------------------------------

def c_view(type, data, images=None, url=""):
    return ev.view(type, data, images or {}, url)


def c_adapter(type, data, images=None, url=""):
    return ev.ADAPTERS[type](data, images or {}, url)


def c_sample(data, image=None, url=""):
    return ev.sample_view(data, image, url)


def c_generic(data, klass=None, url=""):
    return eg.generic_view(data, {}, url, klass)


def c_refs(type, data):
    return ev.IMAGE_REFS[type](data) if type in ev.IMAGE_REFS else {}


def c_range(data, field):
    return ev._range(data, field)


def add_view(name, type, data, images=None, url="http://eln/x"):
    case(name, "view", c_view, type=type, data=data, images=images or {}, url=url)


def add_adapter(name, type, data, images=None, url="http://eln/x"):
    case(name, "adapter", c_adapter, type=type, data=data, images=images or {}, url=url)


def add_refs(name, type, data):
    case(name, "image_refs", c_refs, type=type, data=data)


# -- the fixtures -------------------------------------------------------------------

TYPE_OF = [("sample", "sample"), ("reaction", "reaction"), ("research_plan", "research_plan"),
           ("wellplate", "wellplate"), ("screen", "screen"), ("cell_line", "cell_line"),
           ("device_description", "device_description"), ("sbmm", "sequence_based_macromolecule_sample")]
GENERIC = {"generic_try_v401.json": "try", "generic_wrk_v401.json": "wrk", "generic_all_types_v312.json": "rrr"}


def type_of(path: Path) -> str | None:
    if path.name in GENERIC:
        return GENERIC[path.name]
    for prefix, type_name in TYPE_OF:
        if path.name.startswith(prefix):
            return type_name
    return None


def images_for(type_name: str, data: dict) -> dict:
    refs = c_refs(type_name, data)
    if type_name == "reaction":
        return {"scheme": SCHEME}
    if type_name == "sample":
        return {"image": SVG}
    return {key: (SVG if path.endswith(".svg") else PNG) for key, path in refs.items()}


def mutate(rng: random.Random, data):
    """One or more random type confusions inside a copy of `data`."""
    data = copy.deepcopy(data)
    slots: list = []

    def walk(node):
        if isinstance(node, dict):
            for key in list(node):
                slots.append((node, key))
                walk(node[key])
        elif isinstance(node, list):
            for index in range(len(node)):
                slots.append((node, index))
                walk(node[index])

    walk(data)
    pool = [None, "", " ", 0, 1, -1, 2.5, 0.0, "abc", "12", "1e3", "5..7", True, False, [], {}, [1, "a"],
            {"a": 1, "value": "x"}, "x | y", "<b>&", "2026-01-01", 10**12, "nan", "inf"]
    values = [node[key] for node, key in slots]
    for _ in range(rng.randint(1, 3)):
        if not slots:
            break
        node, key = rng.choice(slots)
        try:
            roll = rng.random()
            if roll < 0.15 and isinstance(node, dict):
                del node[key]
            elif roll < 0.55 and values:
                node[key] = copy.deepcopy(rng.choice(values))
            else:
                node[key] = copy.deepcopy(rng.choice(pool))
        except (KeyError, IndexError):
            pass
    return data


def fixtures() -> None:
    for path in sorted(FIXTURES.glob("*.json")):
        data = load(path.name)
        stem = path.stem
        type_name = type_of(path)
        if stem.endswith("class_v312") and "segment" not in stem:
            add_view(f"{stem}:klass-generic-try", "try", load("generic_try_v401.json"))
            case(f"{stem}:generic_view-klass", "generic_view", c_generic, data=load("generic_try_v401.json"), klass=data)
            continue
        if stem.startswith("generic_segment_class"):
            continue
        if stem.startswith("analyses_sample"):
            case(f"{stem}:analyses", "analyses", ev.analyses_section, data=data)
            sample = dict(load("sample_v401.json"), container=data["container"])
            add_view(f"{stem}:sample+container", "sample", sample, {"image": SVG})
            add_view(f"{stem}:research_plan+container", "research_plan",
                     dict(load("research_plan_v401.json"), container=data["container"]))
            add_view(f"{stem}:generic+container", "try", dict(load("generic_try_v401.json"), container=data["container"]))
            for analysis in ta.analyses_section(data)["analyses"] and ev._analysis_containers(data):
                case(f"{stem}:preview:{analysis.get('id')}", "preview", ev.analysis_preview_attachment, analysis=analysis)
            continue
        if type_name is None:
            continue
        images = images_for(type_name, data)
        add_view(f"{stem}:view", type_name, data, images)
        add_view(f"{stem}:view-noimages", type_name, data, {})
        if path.name not in GENERIC:
            add_adapter(f"{stem}:adapter", type_name, data, images)
        add_refs(f"{stem}:refs", type_name, data)
        if type_name == "sample":
            case(f"{stem}:sample_view-svg", "sample_view", c_sample, data=data, image=SVG["data"], url="")
        if type_name in ("sample", "reaction", "research_plan", "wellplate", "screen", "cell_line",
                         "device_description", "sequence_based_macromolecule_sample"):
            add_view(f"{stem}:view-as-stub", "vessel", data)
        # random mutations: type confusion must give the same model (or only not panic)
        rng = random.Random(f"views:{stem}:{__import__('os').environ.get('VIEWS_SEED', '')}")
        count = (8 if path.stat().st_size < 10_000 else 3) * FUZZ
        for index in range(count):
            mutated = mutate(rng, data)
            add_view(f"{stem}:mut{index}", type_name, mutated, images)
            if type_name != "sample":
                add_refs(f"{stem}:mut{index}:refs", type_name, mutated)


# -- the variants of the Python tests ----------------------------------------------------

def tests_views() -> None:
    for value, digits in [(None, 4), ("", 4), ("  ", 4), (12, 4), ("12", 4), (1.5, 4), (1.0, 4), (122.12133999999999, 4),
                          (122.12133999999999, 6), ("0.98", 4), (0.00004, 4), (-0.00001, 4), ("n/a", 4), (True, 4),
                          ("+5", 4), ("-0", 4), ("007", 4), ("1e3", 4), (" 2.50 ", 4), ("-3.25", 2), (0.5, 0), (1.5, 0),
                          (2.5, 0), (2.675, 2), (1e22, 4), (123456789012345678901234567890, 4), ("123456789012345678901234567890", 4),
                          ([1], 4), ({"a": 1}, 4), ("--5", 4), ("5-", 4), (-7, 3), (3.14159265, 3), (0.1 + 0.2, 6),
                          (100.0, 5), (1234.5678, -1)]:
        case(f"fmt_number:{value!r}:{digits}", "fmt_number", lambda value, digits: ev.fmt_number(value, digits),
             value=value, digits=digits)
    delta = {"ops": [{"insert": "Hello "}, {"insert": {"image": "x.png"}}, {"insert": "world\n"},
                     {"insert": "Second", "attributes": {"bold": True}}, {"insert": "\n"}]}
    inline = {"ops": [{"insert": "a<b> & "}, {"insert": "bold", "attributes": {"bold": True}},
                      {"insert": " "}, {"insert": "both", "attributes": {"bold": True, "italic": True}},
                      {"insert": " "}, {"insert": "u", "attributes": {"underline": True, "strike": True}},
                      {"insert": "2", "attributes": {"script": "sub"}}, {"insert": "3", "attributes": {"script": "super"}},
                      {"insert": "x", "attributes": {"code": True}}, {"insert": "\n"}]}
    blocks = {"ops": [
        {"insert": "Title"}, {"insert": "\n", "attributes": {"header": 1}},
        {"insert": "para one\n\npara two\n"},
        {"insert": "first"}, {"insert": "\n", "attributes": {"list": "bullet"}},
        {"insert": "nested"}, {"insert": "\n", "attributes": {"list": "bullet", "indent": 1}},
        {"insert": "one"}, {"insert": "\n", "attributes": {"list": "ordered"}},
        {"insert": "two"}, {"insert": "\n", "attributes": {"list": "ordered"}},
        {"insert": {"image": "x.png"}}, {"insert": "text\n"},
        {"insert": "again"}, {"insert": "\n", "attributes": {"list": "ordered"}},
        {"insert": "\n\n"}]}
    nasty = {"ops": [{"insert": "<<&>>", "attributes": {"bold": True, "link": "mailto:a@b.c?x=<y>"}},
                     {"insert": "\n"}, {"insert": 7}, {"insert": None}, "bare", {"attributes": {}}]}
    links = {"ops": [{"insert": "ELN", "attributes": {"link": 'https://x.org/?a=1&b="2"\'q'}}, {"insert": "\n"},
                     {"insert": "x", "attributes": {"link": "javascript:alert(1)"}}, {"insert": "\n"},
                     {"insert": "y", "attributes": {"link": " HTTP://UP.example"}}, {"insert": "\n"}]}
    deep = {"ops": [{"insert": "a"}, {"insert": "\n", "attributes": {"list": "ordered", "indent": 2}},
                    {"insert": "b"}, {"insert": "\n", "attributes": {"list": "ordered", "indent": 0}},
                    {"insert": "c"}, {"insert": "\n", "attributes": {"list": "ordered", "indent": 2}},
                    {"insert": "d"}, {"insert": "\n", "attributes": {"list": "bullet", "indent": True}},
                    {"insert": "e"}, {"insert": "\n", "attributes": {"list": "ordered", "indent": -1}},
                    {"insert": "h"}, {"insert": "\n", "attributes": {"header": 2}}, {"insert": "\n", "attributes": {"header": 1}}]}
    texts = [None, "  plain ", delta, json.dumps(delta), '{"ops": broken', {"ops": []}, 5, "plain <text> ", inline,
             json.dumps(inline), blocks, json.dumps(blocks), nasty, links, deep, [1], {"insert": "x"}, {"ops": "str"},
             {"ops": None, "insert": "z"}, "  {\"ops\": [{\"insert\": \"a\\nb\\u00e9 \\ud83d\\ude00\"}]}",
             '{"ops": [{"insert": "raw\ttab\nline"}]}', 5.0, True, "", {}, "{}", '{"ops": 3}', [{"insert": "x"}, "y", 3],
             {"ops": [{"insert": "x"}, {"insert": "\n", "attributes": {"list": "weird"}}]}, "<b> & \"q\" 'p'"]
    for index, value in enumerate(texts):
        case(f"delta_text:{index}", "delta_text", ev.delta_text, value=value)
        case(f"delta_markup:{index}", "delta_markup", ev.delta_markup, value=value)
    # sample variants of test_element_views
    sample = load("sample_v401.json")
    variants = {
        "empty": {"id": 1, "type": "sample", "name": "", "molecule": {}, "xref": {}, "solvent": [], "description": ""},
        "empty2": {"id": 2, "name": "x", "short_label": "A-1", "stereo": {}, "location": "  ", "melting_point": "",
                   "target_amount_value": 0, "density": 0, "molarity_value": 0.0, "purity": None},
        "no-name": dict(sample, name=""),
        "no-name-2": dict(sample, name="", showed_name=""),
        "molarity-l": dict(sample, density=0.0, molarity_value=0.5, target_amount_value=0.2, target_amount_unit="l",
                           real_amount_value=0.0, purity=1.0, metrics="mmmm"),
        "mol": dict(sample, density=1.27, molarity_value=0.0, target_amount_value=10.0, target_amount_unit="mol", purity=1.0),
        "metrics-unun": dict(sample, metrics="unun", density=0.0, molarity_value=0.0),
        "metrics-nnnn": dict(sample, metrics="nnnn", density=0.0, molarity_value=0.0),
        "metrics-short": dict(sample, metrics="mm"),
        "metrics-odd": dict(sample, metrics="mxzm"),
        "real": dict(sample, real_amount_value=0.75, real_amount_unit="g"),
        "decoupled": dict(sample, real_amount_value=0.75, real_amount_unit="g", decoupled=True, molecular_mass=100.0,
                          sum_formula="X2"),
        "mixture": dict(sample, sample_type="Mixture"),
        "mixture-l": dict(sample, sample_type="Mixture", target_amount_unit="l"),
        "mixture-mg": dict(sample, sample_type="Mixture", target_amount_unit="mg"),
        "residues": dict(sample, residues=[{"x": 1}]),
        "unit-mg": dict(sample, target_amount_unit="mg"),
        "unit-odd": dict(sample, target_amount_unit="kg"),
        "unit-l-no-density": dict(sample, target_amount_unit="l", density=0.0, molarity_value=0.0),
        "unit-mol-no-mw": dict(sample, target_amount_unit="mol", molecule={}),
        "decomposed": {"id": 1, "xref": {"melting_point_decomposed": True}},
        "no-iupac": dict(sample, name="", showed_name="", molecule={}),
        "inventory": dict(sample, inventory_sample=True, xref=dict(sample["xref"], inventory_label="INV-1")),
        "flash-dict": dict(sample, xref=dict(sample["xref"], flash_point={"value": 99.5, "unit": "°F"})),
        "xref-order": dict(sample, xref={"zz": "last", "aa": "first", "cas": "1-1-1", "mm_label": "x", "n": {"a": 1}}),
        "composition-order": dict(sample, elemental_compositions=[
            {"composition_type": "formula", "data": {"O": "30", "C": "60", "H": "5"}},
            {"composition_type": "found", "data": {"N": "1", "C": "59.5"}}]),
    }
    for key in ("molecule", "xref", "stereo", "user_labels", "elemental_compositions", "solvent"):
        base = load("sample_v312.json")
        for junk in ("garbage", None, 7, [], {}):
            variants[f"junk-{key}-{junk!r}"] = dict(base, **{key: junk})
    for melting in ("-Infinity..65.0", "300.0..Infinity", "65.0...68.5", "Infinity..Infinity", None, "300", 5, "abc", "", "5.."):
        variants[f"melting-{melting!r}"] = dict(sample, melting_point=melting, boiling_point=melting)
    variants["bounds"] = dict(sample, melting_point_lowerbound=10, melting_point_upperbound=12)
    variants["bounds-low"] = dict(sample, melting_point_lowerbound=10, melting_point_upperbound=None, melting_point=None)
    variants["label-range"] = dict(sample, xref=dict(sample["xref"], melting_point_label=">300"))
    for solvent in ({"label": "THF", "ratio": 1}, ["Hexane"], [{"label": "A", "purity": 0.9, "vendor": "V"}, None, {}, 3],
                    [{"label": "M", "amount_l": 0.0125, "ratio": "1:1"}]):
        variants[f"solvent-{json.dumps(solvent)}"] = dict(sample, solvent=solvent)
        variants[f"solvent-mixture-{json.dumps(solvent)}"] = dict(sample, solvent=solvent, sample_type="Mixture")
    for name, data in variants.items():
        case(f"sample:{name}", "sample_view", c_sample, data=data, image=None, url="")
        if not name.startswith(("junk-", "melting-", "solvent-")):
            add_view(f"sample:{name}:view", "sample", data, {"image": SVG})
    case("sample:big-image+1", "sample_view", c_sample, data=sample, image=fill(ev.MAX_IMAGE_BYTES - 10, prefix="<svg>", suffix="</svg>"), url="")
    case("sample:ok-image", "sample_view", c_sample, data=sample, image="<svg>" + "x" * 1000 + "</svg>", url="")
    case("sample:big-dict-image", "sample_view", c_sample, data=sample,
         image=fill(ev.MAX_IMAGE_BYTES + 1, mime="image/png", encoding="base64"), url="")
    case("sample:empty-image", "sample_view", c_sample, data=sample, image={"mime": "image/png", "data": ""}, url="")
    for ranged in ({"melting_point": "-Infinity..65.0"}, {"melting_point": "300.0..Infinity"}, {"melting_point": "65.0...68.5"},
                   {"melting_point_lowerbound": 10, "melting_point_upperbound": 12}, {"melting_point": "Infinity..Infinity"},
                   {"melting_point": None}, {"xref": {"melting_point_label": ">300"}, "melting_point": "300..300"}):
        case(f"range:{json.dumps(ranged)}", "range", c_range, data=ranged, field="melting_point")
    # reactions
    reaction = load("reaction_v312.json")
    r_variants = {
        "forms": dict(reaction, temperature={"valueUnit": "°F", "userText": "reflux", "data": []}, ph_value=7.25,
                      ph_operator="<", purification=["TLC", "HPLC"], dangerous_products="Mutagenic",
                      timestamp_start="2026-05-05 10:00", rf_value=0.5),
        "temp-range": dict(reaction, temperature={"valueUnit": "°F", "userText": "21 ~ 25", "data": []}),
        "temp-data": dict(reaction, temperature={"valueUnit": "K", "userText": "", "data": [{"value": "300"}, {"value": "300"}]}),
        "temp-low-high": dict(reaction, temperature={"data": [{"value": 10}, {"value": "30.5"}, {"value": None}, 7]}),
        "odd": {"id": 1, "short_label": "R-1", "temperature": None, "vessel_size": None,
                "starting_materials": [{"id": "uuid", "short_label": "x"}, "junk", {}], "products": None,
                "variations": [1, 2], "status": None},
        "one-variation": {"id": 1, "variations": [1]},
        "empty": {"id": 2},
        "duration-display": dict(reaction, duration=None, durationDisplay={"dispValue": 3, "dispUnit": "Day(s)"}),
        "rf-zero": dict(reaction, rf_value=0.0, tlc_solvents="a:b"),
        "vessel": dict(reaction, vessel_size={"amount": 12.5, "unit": "l"}),
        "vessel-zero": dict(reaction, vessel_size={"amount": 0}),
        "sbmm": dict(reaction, reactant_sbmm_samples=[{"id": 4, "short_label": "S", "name": "Enz"}, {"id": "x", "name": "N"}, 3]),
        "equiv": dict(reaction, starting_materials=[dict(reaction["starting_materials"][0], equivalent=2.5, reference=True,
                                                         target_amount_value=0.5, real_amount_value=0, metrics="mmmm")]),
    }
    for name, data in r_variants.items():
        case(f"reaction:{name}", "adapter", c_adapter, type="reaction", data=data, images={"scheme": SCHEME}, url="u")
        if name in ("odd", "empty", "one-variation"):
            add_view(f"reaction:{name}:view", "reaction", data, {"scheme": SCHEME})
    add_view("reaction:big-scheme", "reaction", reaction, {"scheme": fill(ev.MAX_IMAGE_BYTES + 1)})
    for kind in ("reaction", "sample", "research_plan", "wellplate"):
        add_refs(f"refs:{kind}:empty", kind, {})
    add_refs("refs:sample:file", "sample", {"sample_svg_file": "s.svg"})
    add_refs("refs:sample:mol", "sample", {"molecule": {"molecule_svg_file": "m.svg"}})
    add_refs("refs:vessel", "vessel", {"id": 1})
    for kind in ("sample", "reaction", "vessel", "my_generic"):
        add_view(f"stub:{kind}", kind, {"id": 9, "name": "R"} if kind != "my_generic" else {})
    add_view("stub:no-layers", "vessel", {"id": 3, "properties": {}})
    add_view("stub:id-none", "vessel", {})
    # types
    for index, row_index in enumerate((0, 1, 26, 27, 28, 52, 53, 104, 702, 703, -3)):
        case(f"row_label:{row_index}", "row_label", et.row_label, index=row_index)
    for well in ({"position": {"x": 2, "y": 2}}, {"position": {"x": 12, "y": 8}}, {}, {"position": {"x": 0, "y": 1}},
                 {"position": {"x": 3, "y": 27}}, {"position": {"x": "1", "y": 1}}, {"position": [1]}):
        case(f"well_position:{json.dumps(well)}", "well_position", et.well_position, well=well)
    wp = load("wellplate_v401.json")
    wp["wells"] = [{"position": {"x": 1 + i % 50, "y": 1 + i // 50}, "sample": {"id": 1000 + i, "short_label": f"S-{i}"}}
                   for i in range(et.MAX_TABLE_ROWS + 30)]
    add_adapter("wellplate:capped", "wellplate", wp)
    wp2 = load("wellplate_v401.json")
    wp2["wells"] = [w for w in wp2["wells"] if not w["sample"]]
    add_adapter("wellplate:no-filled", "wellplate", wp2)
    rp = {"id": 1, "name": "x", "body": [{"id": "a", "type": "richtext", "value": {"ops": [{"insert": "A & B <c>\n"}]}}]}
    add_adapter("research_plan:richtext", "research_plan", rp)
    rp_fields = load("research_plan_fields_v401.json")
    add_adapter("research_plan:fields-ketcher-only", "research_plan", rp_fields, {"body:c1f5": SVG})
    add_adapter("research_plan:empty-image", "research_plan", rp_fields, {"body:c1f5": {"mime": "image/svg+xml", "data": ""}})
    add_adapter("research_plan:no-images", "research_plan", rp_fields, {})
    for type_name in sorted(et.ADAPTERS):
        for index, data in enumerate(({}, {"id": 1}, {"id": 1, "body": "x", "wells": None, "wellplates": 3,
                                                       "research_plans": [None], "cellline_material": [],
                                                       "sequence_based_macromolecule": "x", "operators": ["a"],
                                                       "readout_titles": 4})):
            add_adapter(f"garbage:{type_name}:{index}", type_name, data)
            add_view(f"garbage:{type_name}:{index}:view", type_name, data)


def tests_generic() -> None:
    field, element, layer = tg.field, tg.element, tg.layer
    singles = [("text", "  hello "), ("textarea", "a\nb"), ("integer", 7), ("integer", "7"), ("number", 2.50),
               ("date", "20/11/2024"), ("datetime", "20/11/2024 09:30:00"), ("checkbox", True), ("checkbox", False),
               ("ontology-select", "CHMO:0000593 | 1H nuclear magnetic resonance spectroscopy"),
               ("ontology-select", "CHMO:0000593"), ("ontology-select", " | x"), ("future", "x"), ("future", {"a": 1}),
               ("future", 3), ("future", [1, "ü", {"k": None, "t": True, "f": 1.5}]), ("future", 2.0), ("future", True),
               ("text", None), ("text", ""), ("text", "   "), ("checkbox", None), ("integer", None), ("select", ""),
               ("table", None), ("upload", {"files": []}), ("upload", None), ("system-defined", ""),
               ("input-group", None), ("drag_sample", None), ("drag_sample", {}), ("datetime-range", None),
               ("wf-next", "abc"), ("dummy", "x"), ("label", "x"), ("formula-field", ""), ("text-formula", ""),
               ("select-multi", None), ("future", None), ("future", {"k": "x" * 5000}), ("future", "é" * 600),
               ("future", {"a\nb": "q\"\\\x01\x7f "})]
    for index, (kind, value) in enumerate(singles):
        add_view(f"single:{index}:{kind}", "gen", element(layer("l", field(kind, "f", value))))
        case(f"single:{index}:{kind}:generic", "generic_view", c_generic,
             data=element(layer("l", field(kind, "f", value))), klass=None, url="")
    for index, more in enumerate((dict(value_system="C", option_layers="temperature"), dict(option_layers="energy"),
                                  dict(value_system="k_j", option_layers="energy"), dict(value_system="mystery"),
                                  dict(value_system="mm_s2"), {})):
        for value in ("25", 3.5, "2", ""):
            add_view(f"system:{index}:{value!r}", "gen", element(layer("l", field("system-defined", "f", value, **more))))
    for system, key in [("temperature", "K"), ("nope", ""), (None, "rpm"), ("molarity", "umol_l"), ("energy", ""),
                        ("energy", "mm_s2"), ("", "zz"), (5, 5), ("duration", "min"), ("heating_rate", "degc_s")]:
        case(f"unit_label:{system}:{key}", "unit_label", eg.unit_label, system=system, key=key)
    options = {"cols": {"options": [{"key": "r", "label": "Red"}, {"key": "g", "label": "Green"}, {"key": 5, "label": ""}]}}
    add_view("select-multi", "gen", element(layer("l", field("select", "s", "g", option_layers="cols"),
                                                 field("select-multi", "m", None, position=2, option_layers="cols",
                                                       sub_fields=[{"id": "1", "type": "select", "value": "r"},
                                                                   {"id": "2", "type": "select", "value": "g"},
                                                                   {"id": "3", "type": "select", "value": "x"}]),
                                                 field("select", "u", "zz", position=3, option_layers="gone"),
                                                 field("select", "n", 5, position=4, option_layers="cols")), options=options))
    base = element(layer("l", field("select", "s", "a", option_layers="o")))
    klass = {"label": "K", "version": "3", "name": "kname",
             "properties_release": {"select_options": {"o": {"options": [{"key": "a", "label": "From class"}]}}}}
    case("opts:base", "generic_view", c_generic, data=base, klass=None, url="")
    case("opts:klass", "generic_view", c_generic, data=base, klass=klass, url="")
    with_klass = dict(base, element_klass=klass)
    case("opts:element_klass", "generic_view", c_generic, data=with_klass, klass=None, url="u")
    with_release = dict(with_klass, properties_release={"select_options": {"o": {"options": [{"key": "a", "label": "From release"}]}}})
    case("opts:release", "generic_view", c_generic, data=with_release, klass=None, url="")
    own = copy.deepcopy(with_release)
    own["properties"]["select_options"] = {"o": {"options": [{"key": "a", "label": "Own"}]}}
    case("opts:own", "generic_view", c_generic, data=own, klass=None, url="")
    case("opts:release-only", "generic_view", c_generic, data=dict(base, properties_release=with_release["properties_release"]),
         klass=None, url="")
    group = field("input-group", "g", None, sub_fields=[
        {"id": "1", "type": "label", "value": "T ="}, {"id": "2", "type": "number", "value": "20"},
        {"id": "3", "type": "system-defined", "value": "5", "value_system": "h", "option_layers": "duration"},
        {"id": "4", "type": "text", "value": ""}, {"id": "5", "type": "select", "value": "r", "option_layers": "cols"}])
    add_view("group", "gen", element(layer("l", group), options=options))
    group["sub_fields"] = [{"id": "1", "type": "label", "value": "T ="}, {"id": "2", "type": "number", "value": ""}]
    add_view("group-label-only", "gen", element(layer("l", group)))
    for start, stop, duration, unit in [("a", "b", "3", "min"), ("a", "", "", "d"), ("", "", "4", "d"), ("", "", "", "d"),
                                        ("", "b", "2.5", "h"), ("a", "b", "1", "zz")]:
        add_view(f"range:{start}{stop}{duration}{unit}", "gen", element(layer("l", field(
            "datetime-range", "f", None, sub_fields=[
                {"type": "text", "value": start, "col_name": "timeStart"},
                {"type": "text", "value": stop, "col_name": "timeStop"},
                {"type": "text", "value": duration, "col_name": "duration", "value_system": unit}]))))
    add_view("upload", "gen", element(layer("l", field("upload", "f", {"files": [
        {"filename": "a.pdf", "label": "A"}, {"filename": "b.txt", "label": "b.txt"}, {"label": "x"}]}))))
    row = {"el_id": 3, "el_type": "sample", "el_label": "S"}
    for kind in ("drag_sample", "drag_element", "sys-reaction", "drag_molecule"):
        for value in ({**row, "el_id": None}, row, {**row, "el_type": "element"}, {**row, "el_type": "element", "el_klass": "try_k"},
                      {"el_id": 8, "el_type": "reaction", "el_label": "R-1"}, {"el_id": 8, "el_type": "molecule", "el_label": "water"},
                      {"el_id": True, "el_type": "sample", "el_name": "N"}, {"el_id": 2, "el_type": "wellplate", "el_short_label": "W-1"},
                      "text"):
            add_view(f"drag:{kind}:{json.dumps(value)}", "gen", element(layer("l", field(kind, "f", value))))
    options2 = {"o": {"options": [{"key": "x", "label": "Ex"}]}}
    table = field("table", "t", None,
                  sub_fields=[{"id": "c1", "type": "text", "col_name": "Name"},
                              {"id": "c2", "type": "system-defined", "col_name": "Temp", "option_layers": "temperature",
                               "value_system": "C"},
                              {"id": "c3", "type": "select", "col_name": "Kind", "option_layers": "o"},
                              {"id": "c4", "type": "drag_sample", "col_name": "Sample"}, {"id": "c5", "type": "text"}],
                  sub_values=[{"id": "r", "c1": "one", "c2": {"value": "20", "value_system": "K"}, "c3": "x",
                               "c4": {"value": {"el_id": 7, "el_type": "sample", "el_label": "API-7"}}},
                              {"id": "s", "c1": "two", "c2": {"value": "", "value_system": "C"}},
                              {"id": "t", "c1": {"value": 4, "value_system": "mm"}, "c2": 12, "c3": "q", "c5": 2.5}])
    add_view("table", "gen", element(layer("l", table), options=options2))
    # conditions
    layers = {"l": {"fields": [field("select", "s", "a"), field("checkbox", "c", True), field("text", "t", "hello")]}}
    a, b, c = tg.cond("l", "s", "a"), tg.cond("l", "s", "b"), tg.cond("l", "t", "hello")
    for name, item in {"none": {}, "a": {"cond_fields": [a]}, "b": {"cond_fields": [b]}, "b-c": {"cond_fields": [b, c]},
                       "b-c-9": {"cond_fields": [b, c], "cond_operator": 9}, "a-c-9": {"cond_fields": [a, c], "cond_operator": 9},
                       "b-0": {"cond_fields": [b], "cond_operator": 0}, "a-0": {"cond_fields": [a], "cond_operator": 0},
                       "a-5": {"cond_fields": [a], "cond_operator": 5}, "b-a-9": {"cond_fields": [b, a], "cond_operator": 9},
                       "nope": {"cond_fields": [tg.cond("nope", "s", "a")]},
                       "nofield": {"cond_fields": [{"layer": "l", "value": "a"}]},
                       "label": {"cond_fields": [tg.cond("l", "s", "a", "Lbl"), c]},
                       "op-str": {"cond_fields": [a], "cond_operator": "1"}, "op-true": {"cond_fields": [a], "cond_operator": True},
                       "junk": {"cond_fields": [None, 3, {"layer": 1}]}, "junk-ok": {"cond_fields": [None, a]}}.items():
        case(f"show:{name}", "show_properties", lambda item, layers: list(eg.show_properties(item, layers)), item=item, layers=layers)
    for stored, wanted in [(True, "true"), (True, "Yes"), (True, "1"), (True, True), (True, "false"), (False, "false"),
                           (None, "no"), (False, False), (False, "true"), (None, "true"), ("x", "true"), ("x", True),
                           ("x", False), ("x", "false"), (0, False), (0, "f"), (1, "t"), (True, 1), (True, None), (False, ""),
                           (True, "  TRUE  "), (False, 0), (True, "T"), (None, None), (1, True)]:
        lay = {"l": {"fields": [field("checkbox", "c", stored)]}}
        case(f"checkbox-cond:{stored!r}:{wanted!r}", "show_properties",
             lambda item, layers: list(eg.show_properties(item, layers)), item={"cond_fields": [tg.cond("l", "c", wanted)]}, layers=lay)
    chosen = field("select-multi", "m", None, sub_fields=[{"value": "a"}, {"value": "b"}])
    for wanted in ("b", "z", "", None, "a"):
        case(f"multi-cond:{wanted!r}", "show_properties", lambda item, layers: list(eg.show_properties(item, layers)),
             item={"cond_fields": [tg.cond("l", "m", wanted)]}, layers={"l": {"fields": [chosen]}})
    case("multi-cond:nothing-chosen", "show_properties", lambda item, layers: list(eg.show_properties(item, layers)),
         item={"cond_fields": [tg.cond("l", "m", "")]}, layers={"l": {"fields": [field("select-multi", "m", None)]}})
    for wanted in ("a", "1", 1, 1.0, True, None):
        case(f"select-cond:{wanted!r}", "show_properties", lambda item, layers: list(eg.show_properties(item, layers)),
             item={"cond_fields": [tg.cond("l", "s", wanted)]}, layers={"l": {"fields": [field("select", "s", 1)]}})
    cond = tg.cond
    layers_list = [
        layer("a", field("select", "kind", "b", position=1, option_layers="o"),
              field("text", "only_a", "A!", position=2, cond_fields=[cond("a", "kind", "a")]),
              field("text", "only_b", "B!", position=3, label="Beta only", cond_fields=[cond("a", "kind", "b", "Shown for b")]),
              field("text", "both", "shown", position=4, cond_operator=9,
                    cond_fields=[cond("a", "kind", "b"), cond("c", "flag", True)])),
        layer("b", field("text", "x", "hidden layer"), label="Hidden", cond_fields=[cond("a", "kind", "a")]),
        layer("c", field("checkbox", "flag", True), label="Shown", cond_fields=[cond("a", "kind", "b")]),
    ]
    add_view("conditions", "gen", element(*layers_list, options={"o": {"options": [{"key": "b", "label": "Bee"}]}}))
    cyc = [layer("a", field("select", "k", "x", position=1),
                 field("text", "gate", "open", position=2, cond_fields=[cond("a", "k", "other")]),
                 field("text", "child", "kid", position=3, cond_fields=[cond("a", "gate", "open")]),
                 field("text", "p", "p", position=4, cond_fields=[cond("a", "q", "q")]),
                 field("text", "q", "q", position=5, cond_fields=[cond("a", "p", "p")]),
                 field("text", "self", "s", position=6, cond_fields=[cond("a", "self", "s")]))]
    add_view("cycles", "gen", element(*cyc))
    # formulas
    def formula_case(text, values=None, **more):
        fields = [field("integer", name, number) for name, number in (values or {}).items()]
        case(f"formula:{text}:{values}:{more}", "formula", eg.formula_value,
             field=field("formula-field", "g", None, formula=text, **more), layer={"fields": fields})

    for text, values in [("i*3", {"i": 7}), ("a+b*2", {"a": 1, "b": 2}), ("(a+b)*2", {"a": 1, "b": 2}), ("a/3", {"a": 1}),
                         ("2**3", {}), ("2^3^2", {}), ("-a+4", {"a": 1}), ("sqrt(a)", {"a": 16}), ("missing+1", {}),
                         ("10%4", {}), ("a*1.5e1", {"a": 2}), ("max(1,a)", {"a": 5}), ("pi", {}), ("e", {}), ("min(3,1,2)", {}),
                         ("abs(-2.5)", {}), ("round(2.5)", {}), ("round(3.5)", {}), ("round(1.234, 2)", {}),
                         ("floor(2.7)+ceil(2.1)", {}), ("log(8, 2)", {}), ("log(1)", {}), ("log(0)", {}), ("log10(1000)", {}),
                         ("exp(1)", {}), ("exp(1000)", {}), ("sin(0)+cos(0)", {}), ("tan(0.5)", {}), ("pow(2,10)", {}),
                         ("pow(2)", {}), ("pow(-8, 0.5)", {}), ("pow(0,-1)", {}), ("1/pow(10,400)", {}), ("10%0", {}),
                         ("5/0", {}), ("0/0", {}), ("1e400", {}), ("1/3+1/3", {}), ("2*-3", {}), ("-2**2", {}), ("2**-1", {}),
                         ("--3", {}), ("+3", {}), ("abs(1,2)", {}), ("sqrt(-1)", {}), ("sqrt()", {}), ("x(1)", {}),
                         ("sqrt(a)(b)", {"a": 4}), (" 1 + 1 ", {}), ("1 2", {}), ("(1", {}), ("1+", {}), ("$", {}),
                         ("", {}), ("   ", {}), ("1.5.5", {}), (".5+.5", {}), ("5.", {}), ("a1+a2", {"a1": 1, "a2": 2}),
                         ("1/3", {}), ("123456789.123456789", {}), ("0.1+0.2", {}), ("1e-7", {}), ("100000*100000*100000", {}),
                         ("log(-1, 2)", {}), ("log(5, 1)", {}), ("log(5, 0)", {}), ("floor(1e300)", {}), ("round(1e300)", {})]:
        formula_case(text, values)
    for decimal in ("2", 3, "0", 0, "abc", None, 2.7, -1, True, "inf", " 4 "):
        formula_case("1/3", decimal=decimal)
    formula_case("2.5*2.5", decimal=1)
    case("formula:system", "formula", eg.formula_value, field=field("formula-field", "g", None, formula="e*2"),
         layer={"fields": [field("system-defined", "e", "2.5", value_system="eV")]})
    case("formula:bad-values", "formula", eg.formula_value, field=field("formula-field", "g", None, formula="a+b+c+d"),
         layer={"fields": [field("integer", "a", "x"), field("integer", "b", True), field("integer", "c", [1]),
                           field("integer", "d", "  7 "), "junk", None]})
    add_view("adjusted", "gen", element(layer("l", field("integer", "i", 2), field(
        "formula-field", "g", "9", position=2, formula="i*3", canAdjust="true"),
        field("formula-field", "h", "6", position=3, formula="i*3", canAdjust=True),
        field("formula-field", "k", "x", position=4, formula="i*3", canAdjust="false"))))
    # text formula
    layers_tf = {"l": {"fields": [field("text", "a", "x"), field("text", "b", ""), field("integer", "n", 5),
                                  field("table", "t", None, sub_values=[{"c": "1"}, {"c": ""}, {"c": "3"}, {"c": {"value": 2.5, "value_system": "mm"}}]),
                                  field("text", "z", 0), field("checkbox", "cb", False), field("text", "obj", {"k": 1})]}}
    for subs in ([{"layer": "l", "field": "a", "separator": "-"}, {"layer": "l", "field": "b", "separator": "-"},
                  {"layer": "l", "field": "n", "separator": ""}],
                 [{"layer": "l", "field": "t[@@]c", "separator": "/"}], [{"layer": "l", "field": "a[@@]b[@@]c", "separator": "/"}],
                 [{"layer": "nope", "field": "a", "separator": "/"}, {"layer": "l", "field": "", "separator": "/"}],
                 [{"layer": "l", "field": "a"}], [{"layer": "l", "field": "z", "separator": ","}, {"layer": "l", "field": "cb", "separator": ","}],
                 [{"layer": "l", "field": "obj", "separator": 3}], [3, None, {}], [{"layer": 5, "field": "a"}]):
        case(f"text_formula:{json.dumps(subs)}", "text_formula", eg.text_formula_value, field={"text_sub_fields": subs},
             layers=layers_tf)
    # order
    layers_o = [layer("late", field("text", "x", "x1"), label="Late", position=30),
                layer("first", field("text", "b", "b2", position=2), field("text", "a", "a1", position=1), label="First", position=10),
                layer("wf2", field("text", "w", "w"), label="Wf two", position=20, wf_position=2),
                layer("wf1", field("text", "w", "w"), label="Wf one", position=20, wf_position=1)]
    data = element(*layers_o)
    for entry, pos in zip(data["properties"]["layers"].values(), (30, 10, 20, 20)):
        entry["position"] = pos
    add_view("order", "gen", data)
    tied = element(layer("zz", field("text", "f", "1"), label="Zed", position=1), layer("aa", field("text", "f", "2"), label="Aye", position=1))
    tied["properties"]["layers"]["zz"]["position"] = 1
    tied["properties"]["layers"]["aa"]["position"] = 1
    add_view("order-ties", "gen", tied)
    add_view("no-label", "gen", element(layer("lay", field("text", "f", "v"), label="")))
    nameless = element(layer("l", field("text", "f", "v")))
    nameless["name"] = ""
    add_view("nameless", "gen", nameless)
    nameless2 = dict(nameless, short_label="")
    add_view("nameless2", "gen", nameless2)
    add_view("same-label", "gen", dict(element(layer("l", field("text", "f", "v"))), name="G-1", properties={
        "version": 2, "layers": {"l": layer("l", field("text", "f", "v"))}}))
    junk = [None, 3, "x", [], {}, {"layers": None}, {"layers": {"a": None, "b": {"fields": None}, "c": {"fields": [None, 3]}}},
            {"layers": {"a": {"key": "a", "fields": [{"type": None, "field": None, "value": {"x": [1]},
                                                    "cond_fields": [None, 3, {"layer": 1}], "sub_fields": "no"}]}}}]
    for index, properties in enumerate(junk):
        for extra in ({}, {"segments": [None, 3, {"properties": properties}], "element_klass": [1], "user_labels": 3}):
            case(f"garbage:{index}:{len(extra)}", "generic_view", c_generic,
                 data={"id": 1, "name": None, "properties": properties, **extra}, klass=None, url="")
            case(f"garbage:{index}:{len(extra)}:segments", "segments", eg.segment_sections,
                 data={"segments": extra.get("segments", properties)})
    fields = [field("table", "t", None, sub_fields=[None, {"id": "a"}, {"type": "select"}], sub_values=[None, 3, {"a": {"x": 1}}]),
              field("input-group", "g", None, sub_fields=[3, None, {"type": "system-defined", "value": "1"}]),
              field("formula-field", "f", None, formula="1+"), field("text-formula", "x", None, text_sub_fields=[3, {}]),
              field("upload", "u", "text"), field("select-multi", "m", None, sub_fields=[None, 3]),
              field("datetime-range", "r", None, sub_fields=[None, 3]), field("drag_sample", "d", "text")]
    add_view("garbage-fields", "gen", element(layer("l", *fields)))
    # segments
    seg = lambda label, text, **more: {"id": 1, "klass_label": label, "properties": {"layers": {  # noqa: E731
        "one": {"key": "one", "label": "One", "position": 1, "fields": [field("text", "t", text)]}}, **more}}
    data = {"segments": [seg("Alpha", "first"), seg("Beta", ""), seg("", "no label"), seg("Gamma", "", select_options={}), {"id": 5}]}
    case("segments:many", "segments", eg.segment_sections, data=data)
    case("segments:none", "segments", eg.segment_sections, data={})
    case("segments:null", "segments", eg.segment_sections, data={"segments": None})
    chosen_seg = seg("Sel", "", select_options={"o": {"options": [{"key": "k", "label": "Kay"}]}})
    chosen_seg["properties"]["layers"]["one"]["fields"] = [field("select", "s", "k", option_layers="o")]
    case("segments:select", "segments", eg.segment_sections, data={"segments": [chosen_seg]})
    chosen_seg["properties"].pop("select_options")
    chosen_seg["properties_release"] = {"select_options": {"o": {"options": [{"key": "k", "label": "Release"}]}}}
    case("segments:release", "segments", eg.segment_sections, data={"segments": [chosen_seg]})
    sample = load("sample_v401.json")
    add_view("segments:on-sample", "sample", dict(sample, segments=[seg("Alpha", "first")]))
    add_view("segments:on-sample-empty", "sample", dict(sample, segments=[]))
    add_view("segments:on-vessel-stub", "vessel", {"segments": [seg("Alpha", "first")]})
    mention = {"id": 7, "short_label": "TRY-7", "name": "Run 7", "element_klass": {"label": "Tryout", "version": "1.2"},
               "properties": {"layers": {"one": {"key": "one", "label": "One", "position": 1, "fields": [
                   {"type": "text", "field": "f", "label": "F", "value": "x", "position": 1}]}}}}
    add_view("mention", "try", mention)
    add_view("mention-number-label", "try", dict(mention, short_label=7, name=0))


def tests_analyses() -> None:
    analysis, container, dataset, attachment = ta.analysis, ta.container, ta.dataset, ta.attachment
    case("an:no-data", "analyses", ev.analyses_section, data={})
    case("an:container-null", "analyses", ev.analyses_section, data={"container": None})
    case("an:sample", "analyses", ev.analyses_section, data=load("sample_v401.json"))
    case("an:empty-container", "analyses", ev.analyses_section, data=container())
    deleted = dict(analysis(name="gone"), is_deleted=True)
    second = dict(analysis(), id=5, name="  ", extended_metadata={"kind": "free text"})
    first = dict(analysis(children=[dataset([attachment(1, is_deleted=True), attachment(2, "b.txt"), {"filename": "no id"}]),
                                    dict(dataset(), id=9, name="", is_deleted=True), dict(dataset(), id=10, name="")],
                          status=None, content={"ops": [{"insert": "\n"}]}), id=6, name="First")
    case("an:order-deleted", "analyses", ev.analyses_section, data=container(first, deleted, second))
    case("an:sizes", "analyses", ev.analyses_section, data=container(analysis(children=[dataset([
        attachment(1, filesize=None, content_type=None), attachment(2, filesize="12"), attachment(3, filesize=True),
        attachment(4, filesize=1.5), attachment(5, filesize=0), attachment(6, previewable=True, content_type="image/png"),
        attachment(7, previewable=True, content_type="text/plain"), attachment(8, is_new=True),
        attachment(9, id="", filename="x")])])))
    layers = {"general": {"key": "general", "label": "General", "position": 1, "fields": [
        {"field": "frequency", "label": "Frequency", "type": "system-defined", "position": 1, "value": "400",
         "option_layers": "frequency", "value_system": "MHz"},
        {"field": "solvent", "label": "Solvent", "type": "text", "position": 2, "value": "CDCl3"},
        {"field": "empty", "label": "Empty", "type": "text", "position": 3, "value": ""}]}}
    meta = {"klass_label": "NMR", "properties": {"layers": layers}}
    case("an:dataset-rows", "analyses", ev.analyses_section,
         data=container(analysis(children=[dataset(dataset=meta)])))
    layers["second"] = {"key": "second", "label": "More", "position": 2,
                        "fields": [{"field": "a", "label": "A", "type": "text", "position": 1, "value": "x"}]}
    case("an:dataset-rows-2", "analyses", ev.analyses_section,
         data=container(analysis(children=[dataset(dataset=meta)])))
    meta2 = dict(meta, properties_release={"select_options": {"o": {"options": [{"key": "k", "label": "Kay"}]}}})
    meta2["properties"] = {"layers": {"g": {"key": "g", "label": "G", "position": 1, "fields": [
        {"field": "s", "label": "S", "type": "select", "option_layers": "o", "position": 1, "value": "k"},
        {"field": "t", "label": "T", "type": "table", "position": 2, "sub_fields": [{"id": "a", "col_name": "A"}],
         "sub_values": [{"a": "1"}]}]}}}
    case("an:dataset-select-table", "analyses", ev.analyses_section, data=container(analysis(children=[dataset(dataset=meta2)])))
    for index, broken in enumerate((None, "x", {"properties": None}, {"properties": {"layers": []}}, {"klass_label": None},
                                    {"klass_label": "K", "properties": {"layers": {}}})):
        case(f"an:broken-meta:{index}", "analyses", ev.analyses_section,
             data=container(analysis(children=[dataset(dataset=broken)])))
    old = attachment(1, "a.png", thumb=True, updated_at="01.01.2024, 10:00:00 +0000")
    new = attachment(2, "b.png", thumb=True, updated_at="02.01.2024, 09:00:00 +0000")
    combined = attachment(3, "My_Combined.png", thumb=True, updated_at="01.01.2020, 10:00:00 +0000")
    for name, atts, meta_ in [("two", [old, new], {}), ("two-rev", [new, old], {}), ("combined", [old, new, combined], {}),
                              ("nothumb", [attachment(4, thumb=False)], {}), ("pref", [old, new], {"preferred_thumbnail": "1"}),
                              ("pref-space", [old, new], {"preferred_thumbnail": " 1 "}),
                              ("pref-int", [old, new], {"preferred_thumbnail": 1}),
                              ("pref-gone", [old, new], {"preferred_thumbnail": "99"}),
                              ("pref-unprev", [dict(old, previewable=False), new], {"preferred_thumbnail": "1"}),
                              ("unprev", [dict(old, previewable=False), dict(new, previewable=False)], {}),
                              ("unprev-first", [dict(new, previewable=False), old], {}),
                              ("deleted", [dict(old, is_deleted=True)], {}),
                              ("garbage-date", [dict(old, thumb=True, updated_at="garbage"), new], {}),
                              ("tie", [dict(old, id=7), dict(old, id=8)], {}),
                              ("str-id", [dict(old, id="5")], {}), ("bad-str-id", [dict(old, id="x5")], {}),
                              ("date-comma", [dict(old, updated_at="3.2.2025 4:5:6"), dict(new, updated_at="3.2.2025, 4:5:7")], {})]:
        case(f"preview:{name}", "preview", ev.analysis_preview_attachment, analysis=analysis(children=[dataset(atts)], **meta_))


def main() -> None:
    if OUT.parent.name == "views":  # the fixtures the Go tests load (testdata/compat/views/fixtures/)
        import shutil

        (OUT.parent / "fixtures").mkdir(exist_ok=True)
        for path in FIXTURES.glob("*.json"):
            shutil.copy(path, OUT.parent / "fixtures" / path.name)
    fixtures()
    tests_views()
    tests_generic()
    tests_analyses()
    OUT.parent.mkdir(parents=True, exist_ok=True)
    text = json.dumps({"cases": CASES}, ensure_ascii=False, separators=(",", ":")).encode("utf-8")
    if OUT.suffix == ".gz":  # the committed file: gzipped, mtime 0 so a rerun gives the same bytes
        import gzip

        OUT.write_bytes(gzip.compress(text, compresslevel=9, mtime=0))
    else:
        OUT.write_bytes(text)
    errors = sum(1 for entry in CASES if entry.get("error"))
    print(f"{len(CASES)} cases ({errors} where Python raised) -> {OUT} ({OUT.stat().st_size // 1024} KiB)")


if __name__ == "__main__":
    main()
