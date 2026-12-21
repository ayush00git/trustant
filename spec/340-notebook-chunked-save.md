# Notebook sidecar saved in chunks: write the first, append the rest

## Problem

The notebook run state (the "sidecar", `.acp-data/notebooks/<sessionId>.json`)
is saved as one JSON document in one request. Each output text is bounded to
200,000 characters, and a step accumulates all its text in one output. Over the
bound the whole save is rejected, and so is every later save of that session:
the step is complete on screen but lost on resume. The file is also written in
place, so a crash during a write can leave it truncated.

## Plan

Save the sidecar as a sequence of records, sent in chunks: the first chunk is
written, the others are appended.

### Format

`.acp-data/notebooks/<sessionId>.jsonl`, one JSON record per line:

- `head`: version 2 and everything but the nodes (source, name, path, SHAs,
  selection, dirty flag, template provenance). Always the first record.
- `node`: `id`, `kind`, `prompt`.
- `output`: the id of its node and one output. An assistant output longer than
  100,000 characters (text or thoughts) is split into several `output` records
  with the same id; loading concatenates them in order.

The in-memory `NotebookSessionState` and what the browser gets back from
`/api/sessions/notebook/get` do not change.

### Saving

- `PUT /api/sessions/notebook {sessionId, saveId, records, last}`: **writes**
  the first chunk to `<sessionId>.jsonl.tmp`, replacing any unfinished save.
- `POST /api/sessions/notebook/append {sessionId, saveId, records, last}`:
  **appends** a chunk. A `saveId` that is not the save in progress is refused
  (`Conflict:`), so two saves cannot interleave.
- The chunk with `last: true` commits: the temporary file is read back,
  assembled and validated, then renamed over `<sessionId>.jsonl`. A reader
  never sees a half-written sidecar, and a rejected save leaves the previous
  one in place.
- `PUT /api/sessions/notebook {sessionId, state}` (the old body) keeps working
  and goes through the same write-then-append path on the server. Fork uses it.
- The browser splits the state into records, groups them into chunks of about
  400,000 characters, and sends them in order. Saves are serialized per
  session; a save overtaken by a newer state before it started is skipped.

### Appending changes

After a full save, a save that only adds to it is appended to the committed
file instead of rewriting it. While a step streams, that is nearly every save.

- The browser keeps the state it last saved and its `saveId`, and computes the
  records that turn it into the new state: the new text of an assistant output
  (in parts of 100,000 characters), a new output, a tool whose title or status
  changed, a `head` when selection, dirty flag, name or provenance changed.
- `POST /api/sessions/notebook/append {sessionId, saveId, records, delta: true}`
  appends them to `<sessionId>.jsonl`. `saveId` must be the save that committed
  the file; otherwise (another tab, a server restart, a save in progress) the
  answer is `Conflict:` and the browser saves in full. `node` records and
  outputs of unknown nodes are refused.
- Reading applies the records in order: text of an assistant output with a
  known id is concatenated, a tool output with a known id is replaced, a later
  `head` replaces the head.
- A change that is not an append (a step added, removed, moved or edited, an
  output dropped or rewritten) is a full save, which also compacts the file.
  So is the first save after a reload or after a failed request.
- Text after the last newline is an append cut short by a crash and is
  ignored: only that change is lost.

### Loading

Reads `<sessionId>.jsonl`; when absent, falls back to the legacy
`<sessionId>.json`, which the next save removes. Delete removes both and the
temporary file.

### Bounds

- one record part: 100,000 characters of text and of thoughts;
- one assembled output: 20,000,000 characters (was 200,000);
- unchanged: 500 nodes, 1,000 outputs per node, 200,000 characters per prompt.

### Files

- `acp/src/types/notebook.ts`: record types.
- `acp/src/services/notebook.ts`: state to records, chunking, record
  validation, records to state, the raised output bound.
- `acp/server/session-store.ts`: write, append, commit, load with fallback.
- `acp/server/routes.ts`, `acp/server/protocol.ts`: the chunk body and the
  append route.
- `acp/web/transport.ts`: chunked, serialized save.
- Tests: `acp/test/notebook.test.ts`, `acp/test/notebook-session-store.test.ts`.
- Specs: `spec/notebook.md`, `spec/acp_processing.md`, `acp/SPEC.md`.

### Out of scope

The bounds of the assembled state (outputs per node, characters per output)
are checked at a full save and at load, not at each append.

Stopping with `length` (the model's output limit) is still reported as a normal
end of the step.

### Branch

`issue-340` is created from `issue-338` (PR #339, not merged yet), in this
repository and in the `acp` submodule, because it builds on its changes.
