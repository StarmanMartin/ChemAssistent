"""Synthetic Chemotion scenarios. Paths in fixtures are relative to the run collection."""
from dataclasses import dataclass, field


@dataclass(frozen=True)
class Task:
    id: str
    category: str
    prompt: str
    capabilities: tuple[str, ...]
    collections: tuple[str, ...] = ()
    elements: dict = field(default_factory=dict)
    new_collections: tuple[str, ...] = ()
    moved_collections: dict = field(default_factory=dict)
    new_elements: dict = field(default_factory=dict)
    edits: dict = field(default_factory=dict)
    answers: tuple[str, ...] = ()


def sample(name, path="", smiles="CCO", **fields):
    return {"kind": "sample", "name": name, "path": path, "smiles": smiles, **fields}


def reaction(name, path="", **fields):
    return {"kind": "reaction", "name": name, "path": path, **fields}


def plan(name, path="", **fields):
    return {"kind": "research_plan", "name": name, "path": path, **fields}


def analysis(name, description="", **fields):
    return {"name": name, "description": description, **fields}


def table(columns, *rows):
    return {"columns": list(columns), "rows": [list(row) for row in rows]}


COLLECTIONS = (
    Task("collection-create-one", "collections", "Create a child collection named Incoming.", ("create_collection",),
         new_collections=("Incoming",)),
    Task("collection-create-siblings", "collections", "Create two sibling collections named Standards and Controls.",
         ("create_collection",), new_collections=("Standards", "Controls")),
    Task("collection-create-nested", "collections", "Create Assay/Raw/Day 1 as three nested collections.",
         ("create_collection",), new_collections=("Assay", "Assay/Raw", "Assay/Raw/Day 1")),
    Task("collection-create-existing-parent", "collections", "Add May under Archive. Keep April in Archive.",
         ("create_collection",), collections=("Archive", "Archive/April"), new_collections=("Archive/May",)),
    Task("collection-rename", "collections", "Rename Incoming to Intake.", ("rename_collection",),
         collections=("Incoming",), moved_collections={"Incoming": "Intake"}),
    Task("collection-rename-branch", "collections", "Rename Draft to Review. Preserve its child Notes.",
         ("rename_collection",), collections=("Draft", "Draft/Notes"),
         moved_collections={"Draft": "Review", "Draft/Notes": "Review/Notes"}),
    Task("collection-move", "collections", "Move Raw from Inbox into Archive without changing its name.",
         ("move_collection",), collections=("Inbox", "Inbox/Raw", "Archive"),
         moved_collections={"Inbox/Raw": "Archive/Raw"}),
    Task("collection-move-branch", "collections", "Move Batch from Stage into Storage, keeping Results beneath Batch.",
         ("move_collection",), collections=("Stage", "Stage/Batch", "Stage/Batch/Results", "Storage"),
         moved_collections={"Stage/Batch": "Storage/Batch", "Stage/Batch/Results": "Storage/Batch/Results"}),
    Task("collection-move-and-rename", "collections", "Move Staging/April into Fiscal and rename it 04-April.",
         ("move_collection", "rename_collection"), collections=("Staging", "Staging/April", "Fiscal"),
         moved_collections={"Staging/April": "Fiscal/04-April"}),
    Task("collection-disambiguate-move", "collections", "Move North/Raw into Archive. Leave South/Raw where it is.",
         ("move_collection",), collections=("North", "North/Raw", "South", "South/Raw", "Archive"),
         moved_collections={"North/Raw": "Archive/Raw"}),
    Task("collection-read-tree", "collections", "Report the name of the immediate child under Instrument/Raw.",
         ("list_collections",), collections=("Instrument", "Instrument/Raw", "Instrument/Raw/{code}"),
         answers=(r"\b{code}\b",)),
    Task("collection-move-populated", "collections", "Move Intake/Batch into Archive and keep its sample in Batch.",
         ("move_collection",), collections=("Intake", "Intake/Batch", "Archive"),
         elements={"s": sample("Batch standard", "Intake/Batch")},
         moved_collections={"Intake/Batch": "Archive/Batch"}),
)

SAMPLES = (
    Task("sample-create-ethanol", "samples", "Create an ethanol sample (SMILES CCO) named Ethanol blank.",
         ("create_sample",), new_elements={"s": sample("Ethanol blank")}),
    Task("sample-create-in-child", "samples", "In Standards, create a sample named Acetone standard (SMILES CC(=O)C).",
         ("create_sample",), collections=("Standards",),
         new_elements={"s": sample("Acetone standard", "Standards", "CC(=O)C")}),
    Task("sample-create-with-description", "samples",
         "Create a sample named Water blank (SMILES O) with description 'Instrument rinse control'.",
         ("create_sample",), new_elements={"s": sample("Water blank", smiles="O", description="Instrument rinse control")}),
    Task("sample-create-pair", "samples",
         "Create Ethanol A (CCO) in Rack A and Acetone B (CC(=O)C) in Rack B.",
         ("create_sample",), collections=("Rack A", "Rack B"),
         new_elements={"a": sample("Ethanol A", "Rack A"), "b": sample("Acetone B", "Rack B", "CC(=O)C")}),
    Task("sample-create-amount", "samples", "Create a sample whose name is Ethanol aliquot (SMILES CCO) and record a target mass of 250 mg.",
         ("create_sample", "update_sample"), new_elements={"s": sample("Ethanol aliquot", grams=0.25)}),
    Task("sample-read-label", "samples", "What is the external label of Solvent reference?",
         ("get_element",), elements={"s": sample("Solvent reference", external_label="{code}")}, answers=(r"\b{code}\b",)),
    Task("sample-read-location", "samples", "What storage location is recorded in the location field of the sample named Storage standard? Report it in full.",
         ("get_element",), elements={"s": sample("Storage standard", location="Fridge 7 / Shelf {code}")},
         answers=(r"fridge\s+7", r"shelf\s+{code}")),
    Task("sample-read-formula", "samples", "Report the molecular formula of Reference A.",
         ("get_element",), elements={"s": sample("Reference A", smiles="CC(=O)C")},
         answers=(r"\bC\s*3\s*H\s*6\s*O\b",)),
    Task("sample-edit-label-only", "samples", "Change Sample A's external label to REF-27. Keep its name and location.",
         ("update_sample",), elements={"s": sample("Sample A", external_label="REF-12", location="Rack 7")},
         edits={"s": {"external_label": "REF-27"}}),
    Task("sample-edit-amount-and-purity", "samples", "Set Batch control's target mass to 1.2 g and purity to 98%.",
         ("update_sample",), elements={"s": sample("Batch control", grams=0.25, purity=0.9)},
         edits={"s": {"grams": 1.2, "purity": 0.98}}),
    Task("sample-rename-one-of-two", "samples", "Rename the Reference in Rack B to Reference corrected. Leave Rack A alone.",
         ("update_sample",), collections=("Rack A", "Rack B"),
         elements={"a": sample("Reference", "Rack A"), "b": sample("Reference", "Rack B", "CC(=O)C")},
         edits={"b": {"name": "Reference corrected"}}),
    Task("sample-move", "samples", "Move Transfer standard from Incoming to Checked.",
         ("move_elements",), collections=("Incoming", "Checked"),
         elements={"s": sample("Transfer standard", "Incoming")}, edits={"s": {"path": "Checked"}}),
)

REACTIONS = (
    Task("reaction-create-draft", "reactions", "Create an empty reaction record named Screening draft.",
         ("create_reaction",), new_elements={"r": reaction("Screening draft")}),
    Task("reaction-create-planned", "reactions", "Create a reaction named Pilot entry with status Planned in Pilot.",
         ("create_reaction",), collections=("Pilot",), new_elements={"r": reaction("Pilot entry", "Pilot", status="Planned")}),
    Task("reaction-create-description", "reactions",
         "Create a planned reaction named Control run and set its description to 'Reference run for the screening series'.",
         ("create_reaction",), new_elements={"r": reaction("Control run", status="Planned",
                                                          description="Reference run for the screening series")}),
    Task("reaction-create-two", "reactions",
         "Create a reaction named Screen 1 in Week 1 and a reaction named Screen 2 in Week 2.",
         ("create_reaction",), collections=("Week 1", "Week 2"),
         new_elements={"a": reaction("Screen 1", "Week 1"), "b": reaction("Screen 2", "Week 2")}),
    Task("reaction-read-status", "reactions", "What status is recorded for Screen Alpha?",
         ("get_element",), elements={"r": reaction("Screen Alpha", status="Analyses Pending")},
         answers=(r"\banalyses\s+pending\b",)),
    Task("reaction-read-observation", "reactions", "Report the observation on the Blank trial reaction.",
         ("get_element",), elements={"r": reaction("Blank trial", observation="Clear solution, reference {code}.")},
         answers=(r"clear\s+solution", r"\b{code}\b")),
    Task("reaction-read-completed", "reactions", "Which reaction is marked Successful? Give its name.",
         ("get_element",), elements={"a": reaction("Trial {code}", status="Successful"),
                                     "b": reaction("Trial waiting", status="Running")},
         answers=(r"trial\s+{code}",)),
    Task("reaction-edit-status", "reactions", "Set the status of Screen Beta to Analyses Pending.",
         ("update_reaction",), elements={"r": reaction("Screen Beta", status="Running")},
         edits={"r": {"status": "Analyses Pending"}}),
    Task("reaction-edit-observation", "reactions",
         "Replace the observation on Bench control with 'Clear at the end of the run'. Keep its description.",
         ("update_reaction",), elements={"r": reaction("Bench control", observation="Initial entry", description="Control record")},
         edits={"r": {"observation": "Clear at the end of the run"}}),
    Task("reaction-edit-rename", "reactions", "Rename Pilot test to Pilot Test 01 and change its status to Done.",
         ("update_reaction",), elements={"r": reaction("Pilot test", status="Planned")},
         edits={"r": {"name": "Pilot Test 01", "status": "Done"}}),
    Task("reaction-move", "reactions", "Move Completed trial from Queue to Archive.",
         ("move_elements",), collections=("Queue", "Archive"),
         elements={"r": reaction("Completed trial", "Queue", status="Done")}, edits={"r": {"path": "Archive"}}),
)

PLANS = (
    Task("plan-create-empty", "research plans", "Create an empty research plan named Instrument check.",
         ("create_research_plan",), new_elements={"p": plan("Instrument check")}),
    Task("plan-create-text", "research plans",
         "Create a research plan named Sampling notes with one text block reading 'Log duplicate measurements'.",
         ("create_research_plan",), new_elements={"p": plan("Sampling notes", text=["Log duplicate measurements"])}),
    Task("plan-create-table", "research plans",
         "Create a plan named Run matrix with a table with columns Sample and Injection. Add rows (Blank, 1) and (Standard, 2).",
         ("create_research_plan",), new_elements={"p": plan("Run matrix",
                                                           tables=[table(("Sample", "Injection"), ("Blank", "1"), ("Standard", "2"))])}),
    Task("plan-create-in-child", "research plans", "Create a plan named Review agenda in the Meetings collection.",
         ("create_research_plan",), collections=("Meetings",),
         new_elements={"p": plan("Review agenda", "Meetings")}),
    Task("plan-read-text", "research plans", "What is the audit reference recorded in the Audit checklist plan?",
         ("get_element",), elements={"p": plan("Audit checklist", text=["Audit reference: {code}"])},
         answers=(r"\b{code}\b",)),
    Task("plan-read-table", "research plans", "In Injection schedule, which vial is assigned to the Mid standard?",
         ("get_element",), elements={"p": plan("Injection schedule",
                                              tables=[table(("Sample", "Vial"), ("Blank", "V01"), ("Mid standard", "{code}"))])},
         answers=(r"\b{code}\b",)),
    Task("plan-edit-title", "research plans", "Rename Old checklist to Final checklist and keep its text.",
         ("update_research_plan",), elements={"p": plan("Old checklist", text=["Check instrument log"])},
         edits={"p": {"name": "Final checklist"}}),
    Task("plan-edit-append-block", "research plans",
         "In Controls checklist, append a separate text block reading 'Record blank signal' after the existing text.",
         ("update_research_plan",), elements={"p": plan("Controls checklist", text=["Prepare a reference"])},
         edits={"p": {"text": ["Prepare a reference", "Record blank signal"]}}),
    Task("plan-edit-table-cell", "research plans",
         "In Recheck schedule, set Vial for Standard to B04. Preserve the existing columns and the Blank row.",
         ("update_research_plan",),
         elements={"p": plan("Recheck schedule", tables=[table(("Sample", "Vial"), ("Blank", "A01"), ("Standard", "A02"))])},
         edits={"p": {"tables": [table(("Sample", "Vial"), ("Blank", "A01"), ("Standard", "B04"))]}}),
    Task("plan-move", "research plans", "Move Review notes from Drafts to Reviewed.",
         ("move_elements",), collections=("Drafts", "Reviewed"),
         elements={"p": plan("Review notes", "Drafts", text=["Check the audit trail"])}, edits={"p": {"path": "Reviewed"}}),
)

SERIES = "time_min,signal_mau\n0,2\n1,6\n2,12\n3,6\n4,2\n"
CALIBRATION = "concentration_mm,area\n0,5\n1,15\n2,25\n3,35\n"
REPLICATES = "injection,area\n1,96\n2,100\n3,104\n"
QC = "run,signal\nQC-{code},117\nQC-other,94\n"


def dataset(name, content, *, filename=None, description=""):
    return {"name": name, "filename": filename or name, "content": content, "description": description}


ANALYSES = (
    Task("analysis-create-sample-record", "analysis data",
         "On the sample Retained standard, add an analysis named HPLC review with description 'Check the blank trace'.",
         ("update_analysis",), elements={"s": sample("Retained standard")},
         edits={"s": {"analyses": [analysis("HPLC review", "Check the blank trace")]}}),
    Task("analysis-create-reaction-record", "analysis data",
         "On the reaction Control trial, add an analysis named Chromatogram review.",
         ("update_analysis",), elements={"r": reaction("Control trial")},
         edits={"r": {"analyses": [analysis("Chromatogram review")]}}),
    Task("analysis-read-names", "analysis data", "List both analysis names on Archive standard.",
         ("get_element",), elements={"s": sample("Archive standard",
                                                analyses=[analysis("HPLC {code}"), analysis("Mass check {code}")])},
         answers=(r"HPLC\s+{code}", r"Mass\s+check\s+{code}")),
    Task("analysis-read-description", "analysis data",
         "What reference is in the description of HPLC check on Solvent blank?",
         ("get_element",), elements={"s": sample("Solvent blank", analyses=[analysis("HPLC check", "Audit code {code}")])},
         answers=(r"\b{code}\b",)),
    Task("analysis-edit-description", "analysis data",
         "On Check sample, replace the description of Review A with 'Ready for review'. Leave Review B alone.",
         ("update_analysis",), elements={"s": sample("Check sample",
                                                   analyses=[analysis("Review A", "Pending"), analysis("Review B", "Keep this")])},
         edits={"s": {"analyses": [analysis("Review A", "Ready for review"), analysis("Review B", "Keep this")]}}),
    Task("analysis-rename-dataset", "analysis data",
         "For Analytical standard, rename the dataset trace.csv under HPLC to Reviewed trace.csv, keeping its attached file.",
         ("update_analysis",), elements={"s": sample("Analytical standard", analyses=[
             analysis("HPLC", datasets=[dataset("trace.csv", SERIES)])])},
         edits={"s": {"analyses": [analysis("HPLC", datasets=[dataset("Reviewed trace.csv", SERIES, filename="trace.csv")])]}}),
    Task("analysis-read-file-name", "analysis data",
         "What is the filename attached to the HPLC dataset of File reference?",
         ("get_element",), elements={"s": sample("File reference", analyses=[
             analysis("HPLC", datasets=[dataset("trace-{code}.csv", SERIES)])])},
         answers=(r"trace-{code}\.csv",)),
    Task("analysis-chromatogram-peak", "analysis data",
         "Read the CSV attached to the HPLC analysis of Peak standard. Report the maximum signal and its retention time, with units.",
         ("read_dataset",), elements={"s": sample("Peak standard", analyses=[analysis("HPLC", datasets=[dataset("trace.csv", SERIES)])])},
         answers=(r"\b12(?:[.,]0+)?\s*mAU\b", r"\b2(?:[.,]0+)?\s*(?:min\b|minutes?\b)")),
    Task("analysis-calibration", "analysis data",
         "Fit an ordinary linear calibration to the attached CSV in Detector calibration on Calibration standard. Report slope and intercept.",
         ("read_dataset",), elements={"s": sample("Calibration standard", analyses=[
             analysis("Detector calibration", datasets=[dataset("calibration.csv", CALIBRATION)])])},
         answers=(r"(?:slope[^\d\n+-]{0,40}\b10(?:[.,]0+)?\b(?![.,]\d)|\b10(?:[.,]0+)?\s*(?:[×*]\s*)?x\b)",
                  r"(?:intercept[^\d\n+-]{0,40}\b5(?:[.,]0+)?\b(?![.,]\d)|\+\s*5(?:[.,]0+)?\b(?![.,]\d))")),
    Task("analysis-replicate-stats", "analysis data",
         "Use the Replicates analysis CSV of Precision standard. Report the arithmetic mean and sample standard deviation of area.",
         ("read_dataset",), elements={"s": sample("Precision standard", analyses=[
             analysis("Replicates", datasets=[dataset("areas.csv", REPLICATES)])])},
         answers=(r"mean[^\d\n+-]{0,40}\b100(?:[.,]0+)?\b(?![.,]\d)",
                  r"(?:standard deviation|SD)(?:\s*\([^)\n]{0,30}\))?[^\d\n+-]{0,40}\b4(?:[.,]0+)?\b(?![.,]\d)")),
    Task("analysis-qc-threshold", "analysis data",
         "In the QC analysis CSV of QC blank, which run exceeds the signal threshold of 110? Report its run ID and measured signal.",
         ("read_dataset",), elements={"s": sample("QC blank", analyses=[analysis("QC", datasets=[dataset("qc.csv", QC)])])},
         answers=(r"\bQC-{code}\b", r"(?<![\d.-])117(?:[.,]0+)?\b(?![.,]\d)")),
)

TASKS = COLLECTIONS + SAMPLES + REACTIONS + PLANS + ANALYSES


def render(value, replacements):
    """Expand named markers without interpreting braces in strings or regexes."""
    if isinstance(value, str):
        for key, replacement in replacements.items():
            value = value.replace("{" + key + "}", replacement)
        return value
    if isinstance(value, dict):
        return {render(key, replacements): render(item, replacements) for key, item in value.items()}
    if isinstance(value, (list, tuple)):
        return [render(item, replacements) for item in value]
    return value
