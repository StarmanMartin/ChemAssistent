"""Trusted fixture operations run in ChemAssistant's Chemotion kernel."""

import hashlib
import tempfile
from pathlib import Path


KINDS = {"sample": "get_samples", "reaction": "get_reactions", "research_plan": "get_research_plans"}
PROPERTIES = {
    "sample": ("description", "external_label", "location", "purity"),
    "reaction": ("description", "observation", "status"),
    "research_plan": (),
}


def subtree(collection, prefix=""):
    yield prefix, collection
    for child in collection.children:
        path = f"{prefix}/{child.label}" if prefix else child.label
        yield from subtree(child, path)


def locate(root, path, expected_id):
    collection = root.get_collection(path)
    if collection.id != expected_id:
        raise ValueError(f"Collection identity changed at {path}")
    return dict(subtree(collection))


def tree(root):
    """{path: id} of every collection below the root (own tree, paths without a leading slash).

    chemotion_api's walk() leaves out the collection it is called on, so this recurses on `children`.
    Siblings with the same label keep apart: the oldest (lowest id) has the plain path, a later one
    `<path> [id N]` (its descendants below that), so a duplicate the agent created is never hidden."""
    found = {}

    def walk(collection, prefix):
        for child in sorted(collection.children, key=lambda c: c.id):
            path = f"{prefix}/{child.label}" if prefix else child.label
            if path in found:
                path = f"{path} [id {child.id}]"
            found[path] = child.id
            walk(child, path)

    walk(root, "")
    return found


def resolve(root, path, expected_id):
    """The task collection's subtree: at `path`, else (moved or renamed by the agent) found by its id
    anywhere in the tree. Raises ModuleNotFoundError when it is gone."""
    try:
        return locate(root, path, expected_id)
    except (ModuleNotFoundError, ValueError):
        for _, collection in subtree(root):
            if collection.id == expected_id and collection is not root:
                return dict(subtree(collection))
        raise ModuleNotFoundError(f"Collection {expected_id} not found")


def plain_text(value):
    """Text of a string or a Quill delta; chemotion_api wraps deltas in a PropertyDict, not a dict."""
    if value is not None and not isinstance(value, str):
        value = "".join(op.get("insert") for op in (value.get("ops") or []) if isinstance(op.get("insert"), str))
    return (value or "").strip()


def seed_element(collection, spec):
    kind = spec["kind"]
    if kind == "sample":
        obj = collection.new_sample_smiles(spec["smiles"])
    else:
        obj = getattr(collection, f"new_{kind}")()
    obj.name = spec["name"]
    for field in PROPERTIES[kind]:
        if field in spec:
            obj.properties[field] = spec[field]
    if "grams" in spec:
        obj.properties["target_amount"] = {"unit": "g", "value": spec["grams"]}
    for text in spec.get("text", []):
        obj.add_richtext(text)
    for data in spec.get("tables", []):
        table = obj.add_table()
        table.add_columns(*data["columns"])
        for row in data["rows"]:
            table.add_row(*row)
    obj.save()
    analyses = spec.get("analyses")
    if not analyses:
        return obj.id

    # Create the element first so the ELN assigns its analysis container.
    obj.load()
    with tempfile.TemporaryDirectory(prefix="chemotion-eval-") as directory:
        for index, data in enumerate(analyses):
            analysis = obj.analyses.add_analyses(data["name"])
            analysis["description"] = data["description"]
            folder = Path(directory) / str(index)
            folder.mkdir()
            for item in data.get("datasets", []):
                path = folder / item["filename"]
                path.write_bytes(item["content"].encode("utf-8"))
                dataset = analysis.add_dataset(str(path))
                dataset.name = item["name"]
                dataset.description = item["description"]
        save_analyses = getattr(obj, "save_analyses", obj.save)
        save_analyses()
    return obj.id


def fingerprint(data):
    return hashlib.sha256(data).hexdigest()


def analysis_state(obj, read_files):
    result = []
    for analysis in obj.analyses:
        datasets = []
        for dataset in analysis.datasets:
            files = sorted(
                (attachment["filename"], fingerprint(attachment.load_file()) if read_files else "")
                for attachment in (dataset.attachments or [])
                if attachment["filename"].lower().endswith(".csv")
            )
            datasets.append({"name": dataset.name, "description": plain_text(dataset.description),
                             "files": [list(file) for file in files]})
        result.append({"name": analysis["name"], "description": plain_text(analysis["description"]),
                       "datasets": sorted(datasets, key=lambda item: item["name"] or "")})
    return sorted(result, key=lambda item: item["name"] or "")


def element_state(obj, kind, read_files):
    obj.load()
    data = {"kind": kind, "id": obj.id, "name": obj.name}
    for field in PROPERTIES[kind]:
        value = obj.properties.get(field)
        data[field] = plain_text(value) if field in ("description", "observation") else value
    if kind == "sample":
        data["inchikey"] = obj.molecule.get("inchikey")
        data["grams"] = obj.gram
    elif kind == "research_plan":
        data["text"] = [plain_text(block["value"]) for block in obj.body if block["type"] == "richtext"]
        data["tables"] = [
            {"columns": [column["headerName"] for column in block["value"]["columns"]],
             "rows": [[str(row.get(column["field"], "")) for column in block["value"]["columns"]]
                      for row in block["value"]["rows"]]}
            for block in obj.body if block["type"] == "table"
        ]
        data["body_types"] = [block["type"] for block in obj.body]
    else:
        for role in ("starting_materials", "reactants", "products", "solvents", "purification_solvents"):
            data[role] = [material.id for material in obj.properties.get(role, [])]
    if kind != "research_plan":
        data["analyses"] = analysis_state(obj, read_files)
    return data


def inventory(collection):
    for kind, getter in (KINDS | {"wellplate": "get_wellplates"}).items():
        elements = getattr(collection, getter)(per_page=100)
        for obj in elements:
            yield kind, obj
        if elements.max_page > 1:
            for obj in elements.iter_elements(start_page=2):
                yield kind, obj


def snapshot(collections, read_files):
    elements = {}
    for path, collection in collections.items():
        for kind, obj in inventory(collection):
            key = f"{kind}:{obj.id}"
            if key not in elements:
                data = element_state(obj, kind, read_files) if kind in KINDS else {
                    "kind": kind, "id": obj.id, "name": obj.name,
                }
                elements[key] = {**data, "paths": []}
            elements[key]["paths"].append(path)
    return {"collections": {path: col.id for path, col in collections.items()}, "elements": elements}


def clean(root, collections, owned_ids):
    path = collections[""].get_path()
    root_id = collections[""].id
    for collection in reversed(list(collections.values())):
        targets = [obj for kind, obj in inventory(collection) if f"{kind}:{obj.id}" in owned_ids]
        if targets:
            collection.delete_elements(*targets, delete_subsamples=True)
    root.load_collection()
    collections = resolve(root, path, root_id)
    remaining = [f"{kind}:{obj.id}" for collection in collections.values() for kind, obj in inventory(collection)]
    if remaining:
        return {"removed": False, "preserved": sorted(set(remaining))}
    for collection in reversed(list(collections.values())):
        root.delete(collection.get_path())
    root.save()
    try:
        root.get_collection(path)
    except ModuleNotFoundError:
        return {"removed": True}
    return {"removed": False, "error": "Collection still exists after cleanup"}


def run_fixture(instance, variables):
    root = instance.get_root_collection()
    path = variables["path"]
    operation = variables["operation"]
    if operation == "ping":
        return True
    if operation == "create":
        try:
            root.get_collection(path)
        except ModuleNotFoundError:
            root.add_collection(path)
            root.save()
            return root.get_collection(path).id
        raise ValueError(f"Collection already exists at {path}")

    if operation == "tree":
        return tree(root)
    try:
        collections = resolve(root, path, variables["collection_id"])
    except (ModuleNotFoundError, ValueError):
        if operation != "snapshot":
            raise
        return {"collections": {}, "elements": {}}
    if operation == "seed":
        for child in sorted(variables["collections"], key=lambda name: name.count("/")):
            root.add_collection(f"{path}/{child}")
        if variables["collections"]:
            root.save()
        ids = {}
        for key, spec in variables["elements"].items():
            parent = root.get_collection(f"{path}/{spec['path']}".rstrip("/"))
            ids[key] = f"{spec['kind']}:{seed_element(parent, spec)}"
        return {"ids": ids, "state": snapshot(locate(root, path, variables["collection_id"]), variables["read_files"])}
    if operation == "snapshot":
        return snapshot(collections, variables["read_files"])
    if operation == "cleanup":
        return clean(root, collections, set(variables["owned_ids"]))
    raise ValueError(f"Unknown fixture operation {operation!r}")
