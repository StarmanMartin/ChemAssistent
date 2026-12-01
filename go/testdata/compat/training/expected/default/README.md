# ChemAssistent teaching data

Exported 2026-01-01 from 36 recorded conversations of the built-in
agent; 23 were used.

| file | rows | train | validation | test |
|---|---|---|---|---|
| `sft.jsonl` | 23 | 20 | 0 | 3 |
| `preference.jsonl` | 4 | 3 | 0 | 1 |
| `kto.jsonl` | 26 | 23 | 0 | 3 |

Split by conversation (never within one), from a hash of its id: 80% / 10% / 10%.

Skipped conversations:
- duplicate: 3
- empty: 1
- format: 2
- no_done_turn: 2
- unreadable: 3
- unresolved_failure: 2

## Files

- `sft.jsonl`: one conversation per line, `messages` (system, user, assistant with `tool_calls`,
  `tool`) plus `tools` (OpenAI tool schemas) and `meta`. For TRL `SFTTrainer` (conversational format,
  `assistant_only_loss=True` needs a chat template with generation markers).
- `preference.jsonl`: `prompt`, `chosen`, `rejected` (lists of messages), TRL `DPOTrainer`
  conversational format. `source` is `edited` (the user changed the code before running it: chosen =
  the code that ran) or `fixed` (a failed or rejected call that a later call of the same turn fixed).
- `kto.jsonl`: `prompt`, `completion`, `label` (bool), TRL `KTOTrainer` unpaired format. `source` is
  `run` (a code call: label = it ran successfully) or `rating` (the user's good/bad answer rating).
- `meta.jsonl`: one line per recorded conversation: used or the reason it was skipped, and its metadata.

## Curation

- Only turns up to the last one that ended normally; a turn with an abandoned call, or (default) with a
  rejected or failed call that no later call fixed, ends the conversation before it.
- Failed and rejected calls that a later call of the same tool fixed are removed from the conversation
  (recovery kept in the data: no).
- Code the user edited before it ran replaces the model's version in the conversation.
- Reasoning content kept: no. Reminders the app added to tool answers
  are removed.
- Every code call must parse as Python and every tool call needs JSON object arguments.
- Exact duplicates (same first message and code) are dropped.

## Privacy

Removed or replaced: the ELN URL, the login name, secrets (tokens, passwords), e-mail addresses and local
paths (state and workspace folders, home directory). 18 replacements were made
(3 of them passwords or tokens).
The ELN data itself (sample and reaction names, structures, values, files) is NOT removed: check the data
before you share it.
