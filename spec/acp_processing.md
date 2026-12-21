# How TruACP processes a request

What happens between a click on **Run** (or Enter in the composer) and the
answer on screen, and what happens at the limits. Sources are under
`main/acp/`; related specs: [notebook.md](notebook.md), [pi.md](pi.md),
[trustant-pi-runtime.md](trustant-pi-runtime.md),
[338-truacp-log.md](338-truacp-log.md).

## The chain

```
browser (web/ChatApp.tsx)
  │  POST /api/session/prompt {sessionId, content}     ← one HTTP request per prompt, open for the whole run
  │  WebSocket: sessionUpdate events                   ← the streamed answer
TruACP server (server/, Node, :4096, cwd = the workbench)
  │  ACP: JSON-RPC over stdio, session/prompt + session/update
pi-acp (the harness adapter, one process per agent)
  │  pi RPC: newline-delimited JSON over stdio
pi --mode rpc (one process per session)
  │  HTTPS, OpenAI chat-completions
model provider
```

Trustant starts TruACP as `truacp --port 4096 --dir <workbench>`
([launch.go](../main/launch.go)). With Hermes the adapter is `hermes acp`
instead of `pi-acp`; the browser and server side are the same, the Pi-specific
parts below (extension, compaction, `agent_settled`) do not apply.

## What the frontend sends

The frontend does **not** send the nodes. The notebook (nodes, outputs,
selection) is browser state. For each run it sends **only the text of one
prompt**: `content: [{type: "text", text: <node prompt>}]`.

- **Run / Run next step**: the selected node's prompt.
- **Run all steps**: one prompt request per notebook node, awaited one at a
  time; the prompt is re-read just before each step.
- **Composer input** with a template loaded: an ad-hoc `input` node is inserted
  and its text is sent the same way. Without a template it is a plain chat
  message.

Before sending, the browser adds an empty assistant output to the node; the
streamed text, thoughts and tool calls are appended to it as they arrive.

## What happens when the harness is invoked

1. **Server** (`POST /api/session/prompt`, [routes.ts](../main/acp/server/routes.ts)):
   finds the ACP client owning the session, logs `prompt_start`, and calls
   `session/prompt`. The HTTP request stays open until the agent answers.
2. **pi-acp** ([agent.ts](../main/acp/pi-acp/src/acp/agent.ts),
   [session.ts](../main/acp/pi-acp/src/acp/session.ts)): a message starting with
   `/` that is a built-in command (`/compact`, `/autocompact`, …) is handled
   there and returns at once. Anything else goes to pi as a `prompt` RPC. If a
   turn is already running the prompt is **queued** behind it (the UI disables
   Run while a turn is live, so this should not happen from the notebook).
3. **pi** runs the agent loop: provider request → tool calls → provider request
   … until the model stops. The managed extension
   ([trustant-runtime.ts](../main/acp/extensions/trustant-runtime.ts)) hooks
   into it: it appends the Trustant runtime section to the system prompt, sets
   `reasoning_effort` from the toolbar Thinking value, applies the tool
   policies, and aborts a reply that keeps repeating the same text.
4. **Streaming back**: pi events become ACP `session/update` notifications
   (`agent_message_chunk`, `agent_thought_chunk`, `tool_call`,
   `tool_call_update`, and activity: Thinking, Writing response, Retrying,
   Compacting context, Idle). The server redacts known secrets and forwards each
   one verbatim on the WebSocket.
5. **End of the turn**: only pi's `agent_settled` ends it. `turn_end` and
   `agent_end` do not: after them pi may still retry a provider error, or
   compact and continue. pi-acp then flushes pending updates, resolves
   `session/prompt`, and starts the next queued prompt if any.

## Possible outcomes

| What happened | `session/prompt` | `/api/session/prompt` | Notebook step |
| --- | --- | --- | --- |
| Model finished | `end_turn` | `{ok, stopReason: "end_turn"}` | **Run**, selection advances |
| User pressed Stop | `cancelled` | `{ok, stopReason: "cancelled"}` | cancelled, no error, selection stays |
| pi refused the prompt, or the run ended on a provider error after pi's retries | request fails with pi's message | error | **failed**, error shown, Run all stops |
| Agent refused (`refusal`) | `refusal` | `{ok, stopReason: "refusal"}` | failed: "The agent refused to run this step." |
| Returned with no message, thought or tool call | `end_turn` | `{ok, …}` | failed: "The agent returned nothing for this step"; the empty output is removed |
| Repeated-text abort by the extension | error | error | failed |
| Agent process died, or was replaced by another tab / reload / agent switch | request fails | error | failed |

Every prompt leaves `prompt_start` and one of `prompt_end`,
`prompt_INTERRUPTED`, `prompt_end_ABNORMAL`, `prompt_error` in
`$WORKSPACE_DIR/truacp.err`, never its text. A start with no end is a hung turn.

## How the max output is managed

TruACP sets no output limit of its own. The limit is the model's `maxTokens` in
Pi's `models.json`, written by Trustant Configure: the model's `maxOutput` from
the workspace `models` map, else **32768** ([pi.md](pi.md)). pi sends it to the
provider.

Other caps on output, none of which cut the model's reply:

- composer shell passthrough (`/api/session/shell`): 256 KB of output, 30 s,
  then `[output truncated]`;
- tool output given back to the model: pi truncates it at 50 KB or 2,000
  lines, whichever comes first;
- one assistant output in the notebook sidecar: 20,000,000 characters, stored
  in parts of 100,000 (see overflow below).

## How the notebook is saved, and where

Three separate stores:

| What | Where | Written by | When |
| --- | --- | --- | --- |
| The prompts (the template) | `<workbench>/template.md`, staged with `git add`, committed by the app's own save | `PUT /api/notebooks/save-local` | every edit to the prompt set (write-through) |
| The run state: nodes incl. ad-hoc inputs, outputs, selection, dirty flag, provenance | `<workbench>/.acp-data/notebooks/<sessionId>.jsonl` (the "sidecar") | `PUT /api/sessions/notebook`, then `POST /api/sessions/notebook/append` | 150 ms after any notebook change, so also while output streams |
| The conversation the model sees | pi's session file under `~/.pi/agent/sessions/` | pi | as the run proceeds |

`.acp-data/` also holds the session index (last 50 sessions). It is in the
managed `.gitignore` block, so run state is never committed or published; only
`template.md` travels with the app. **Save to GitHub** additionally publishes
`template.md` to the template repository.

The sidecar is saved **in chunks**
([340-notebook-chunked-save.md](340-notebook-chunked-save.md)). The browser
turns the state into records, one JSON line each: a `head` (everything but the
nodes), a `node` per node, an `output` per output. An assistant output longer
than 100,000 characters becomes several `output` records with the same id. The
records are grouped into requests of about 400,000 characters:

1. `PUT /api/sessions/notebook` **writes** the first chunk to
   `<sessionId>.jsonl.tmp`;
2. `POST /api/sessions/notebook/append` **appends** each following chunk;
3. the chunk with `last: true` commits: the server assembles and validates the
   whole state, then renames the temporary file over `<sessionId>.jsonl`.

So a reader never sees a half-written sidecar, and a rejected or interrupted
save leaves the previous one in place. Saves of a session run one after the
other; an append that belongs to a replaced save is refused.

After that first full save, **only what changed is appended**. While a step
streams the state only grows (more text, another tool call, a new status, the
selection), so the browser sends just those records with `delta: true` and the
server appends them to `<sessionId>.jsonl`: new text extends its output, a tool
record replaces the one with the same id, a `head` replaces the head. A change
that is not an append (a step added, removed, moved or edited, an output
dropped) is saved in full again, which also compacts the file. So is the first
save after a reload, a server restart, or a save from another tab: the server
then answers `Conflict` and the browser rewrites the sidecar. An append cut
short by a crash loses that change only.

The server whitelists each record (unknown fields dropped). Resume reads the
sidecar back and joins the parts; fork copies it; a new session starts without
one. A sidecar from before this format (`<sessionId>.json`) is still read, and
removed by the next save. Tool calls are kept as id, title and status only.

## How the context is sent to the model

TruACP sends one prompt and nothing else: no history, no nodes, no previous
outputs. **pi owns the context.** All steps of a notebook run in the same ACP
session, so pi appends each prompt to that session's history and builds every
provider request from:

- its system prompt, plus the Trustant runtime section appended by the
  extension at each `before_agent_start` (re-read from the runtime manifest, so
  it survives compaction);
- the session history: earlier prompts, replies, tool calls and results, or
  their compaction summary;
- the tool definitions (pi's tools, the extension's, the MCP adapter's).

The context budget is the model's `contextWindow` in `models.json`: `maxToken`,
else `maxInput`, else **128000**. Consequences: a step sees what earlier steps
did; ad-hoc inputs are in the context even though they are not in
`template.md`; a new session starts empty; editing or removing a node does not
remove what it already put in the context.

## Overflow

**Output.** When the model hits `maxTokens` the provider stops with `length`.
pi ends the run normally, so the step shows as **Run** with a truncated reply.
The only trace is `run_end stopReason=length` in `truacp.err`. Nothing is
retried or continued automatically.

**Context.** pi compacts automatically (its own setting, on by default;
`/autocompact` toggles it, `/compact` forces it): older history is replaced by a
summary and the run continues. The UI shows **Compacting context**, and the
prompt stays open across it. Trustant does not configure pi's compaction
thresholds, so pi's defaults apply: it compacts when the context exceeds
`contextWindow` minus `reserveTokens` (16384), and keeps the most recent
`keepRecentTokens` (20000) unsummarized. If the provider still rejects the
request, pi retries (**Retrying**, by default 3 times, after 2, 4 and 8
seconds), and when retries are exhausted the run ends on an error: the
step fails with the provider's message. A wrong `contextWindow` (catalog
reports no size, or too large a one) is the usual cause; fix it per model in
Configure.

**Notebook size.** A long output no longer overflows: it is split into parts
when saved. The remaining bounds are:

- 500 nodes;
- 1,000 outputs per node;
- 200,000 characters per prompt;
- 20,000,000 characters per output text and per output thoughts;
- tool title 2,000 and status 200 characters (cut to fit, not rejected).

Over a hard bound the save is **rejected** at commit (`Bad request: invalid
notebook …`): the error is shown, the sidecar keeps its last valid content, and
the browser keeps the full state until reload. Every later save of that session
is rejected too, so its changes are lost on resume. `template.md` is
unaffected: it holds prompts only and is written by its own route. HTTP request
bodies have no size limit.

The pi defaults quoted here (compaction, retries, tool output) are from the
documentation of pi 0.80.9; `pi.version` pins 1.10.0, so check them there
before relying on a number.
