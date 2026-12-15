# Notebook steps marked "Run" that never ran, with "agent is working" stuck

## Context
Symptom: a
template (notebook) step shows the **Run** badge but its prompt never executed,
and the UI only shows the "Working/Thinking" activity bar.

Key fact: a card's badge is `hasRun = node.outputs.length > 0`
(main/acp/web/NotebookNodeView.tsx:105), and `executeNotebookNode` pushes an
**empty assistant output before sending the prompt**
(main/acp/web/ChatApp.tsx:942-964). So any step whose `sendPrompt` returns
without the agent doing anything reads as "Run".

## Causes (most likely first)

1. **pi-acp ends the turn at the first `agent_end`, ignoring `willRetry`.**
   Current pi emits `agent_end` with `willRetry: true` when it is about to
   auto-retry (provider error, overload, rate limit) or overflow-compact and
   continue (pi agent-session.js:353, 1534-1556). pi-acp
   (pi-acp/src/acp/session.ts:830) resolves the ACP prompt and emits `idle`
   anyway. Then:
   - the step finishes as "ok" with an empty or partial output, so the badge says "Run";
   - pi keeps working (auto_retry → activity "Thinking", active=true), so the
     spinner comes back; its text is no longer routed to the step
     (`activeNotebookNodeRef` is null, ChatApp.tsx:424) and lands in the chat
     turns or nowhere;
   - Run all immediately sends the next step while pi is still streaming:
     see cause 2.

2. **"Agent is already processing" is reported as success.** pi refuses a
   `prompt` without `streamingBehavior` while it is streaming
   (agent-session.js:828-830). pi-acp's `startTurn` catches that and resolves
   `stopReason: 'error'` (session.ts:494-505). `AcpClient.sendPrompt`
   (src/acp/acp-client.ts:668-711) never checks `stopReason` other than
   `end_turn`, the server route returns `{ok:true}`, and `executeNotebookNode`
   returns `"ok"` and **advances the selection**. Result: the step is marked
   "Run" with an empty output, and Run all walks through the remaining steps the
   same way. The SPEC already notes that stopReason "is discarded at three
   layers".

3. **pi-acp queues prompts behind an in-flight turn.** If a turn is still
   running when a step is run (session.ts:347-369), the prompt is queued and
   only "Queued message (position N)" is emitted. Ways this happens:
   - The step **Run** button is disabled only by `busy || notebookBusy`
     (NotebookNodeView.tsx:150; ChatApp.tsx:2689), not by `running`. So it can
     be clicked while an ordinary chat turn or a leftover turn from cause 1
     is active.
   - The bootstrap Run all only waits for `!running`
     (ChatApp.tsx:1706-1711), which is client state that can be stale.

   If that turn never reaches `agent_end` (a wedged provider, or pi dying
   without an error), the queued step waits forever: it shows "Running…" or
   the activity bar indefinitely.

4. **Lost WebSocket updates leave `running` stuck.** Updates are broadcast
   only to sockets that are open at that moment (server/index.ts:319-322). The
   client reconnects after 1s with no replay (web/transport.ts:486-495).
   `running` is driven only by `session_info_update` activity
   (ChatApp.tsx:564-567); unlike `send()`, notebook steps never reset it in a
   `finally`. If the final `idle` update is dropped (a socket blip through the
   Go `truacp.` proxy, a laptop sleep, an iframe reload), the activity bar stays
   on "Working" and blocks the run controls, while the step itself already
   completed or completed empty. Streamed text lost the same way gives an empty
   output, which still shows "Run".

5. **Silent early return.** `executeNotebookNode` returns `"failed"`
   **without setting an error** when there is no session yet or
   `notebookRunningRef` is already set (ChatApp.tsx:936). A Run click or a
   bootstrap run before the session is ready, or during another step, does
   nothing visible.

6. **Swallowed errors.** `isUserAbortedError` / `isEmptyResponseError`
   (acp-client.ts:705-707) return normally. An aborted or empty provider
   response counts as a successful step: "Run" with no output.

Minor: pi now emits `compaction_start`/`compaction_end`, but pi-acp listens for
`auto_compaction_*` (session.ts:808-816). Compaction is therefore invisible: a
long pause shows as plain "Thinking".

## Fix plan
- pi-acp: on `agent_end` with `willRetry`, keep the turn pending until the
  final `agent_end`; map `compaction_*` events.
- Carry `stopReason` through `sendPrompt` → route → transport; treat
  `error`/`refusal` as a failed step (no advance, show an error).
- Disable step Run / Run all while `running`; surface the early-return cases.
- In `executeNotebookNode`'s `finally`, reconcile activity (re-query the session
  state or clear `running`) so a lost `idle` cannot stick; optionally re-sync
  on WS reconnect.
- Only mark a step "Run" when it produced output or the turn ended `end_turn`.

## Verification (when fixing)
- Force a provider error/429 (bad key, or a mock provider) during Run all.
  The step must show failed and Run all must stop.
- Click step Run during a chat turn: it must be disabled.
- Kill the WS mid-turn (devtools offline for 2s). The activity must clear when
  the turn ends.
- `cd main/acp && npm test`; `cd main/acp/pi-acp && npm test`.

## Implemented

pi-acp fork (`main/acp/pi-acp`):
- `src/acp/session.ts`: the prompt stays open across `agent_end` with
  `willRetry: true`. Once the process has seen an `agent_settled` (pi 0.80.4+;
  0.82.0 is pinned), it ends only there, so post-run compaction and continuation
  are covered. Before the first settle it ends at `agent_end`, as before, and
  that run's late settle is swallowed so it cannot end the next queued prompt.
  A run whose last assistant message ended on `error`, or a prompt pi refused,
  resolves `error` with pi's message (`takeLastError`). `compaction_*` events
  are mapped next to the old `auto_compaction_*`.
- `src/acp/agent.ts`: a failed run fails `session/prompt` with an internal error
  carrying that message, instead of answering `end_turn`.
- Tests: `test/component/session-run-settle.test.ts`.

TruACP (`main/acp`):
- `AcpClient.sendPrompt` returns the stop reason; `POST /api/session/prompt`
  answers `{ok, stopReason}` (`PromptResponse`); `transport.sendPrompt` returns
  it, with "end_turn" from an older server.
- `executeNotebookNode` counts the messages, thoughts and tool calls streamed into
  the step, and classifies the result with `notebookStepOutcome`. Cancelled, refused
  or empty steps are not ok: the empty placeholder is removed
  (`dropEmptyAssistantOutput`), an error is shown, and Run all stops. The
  no-session and step-already-running refusals now show an error. The `finally`
  clears `running`/activity like `send()` does.
- Step Run, Run next and Run all are disabled while `running`.
- `transport.onReconnect`: on a WebSocket reconnect with no prompt of the page
  in flight, the activity bar is cleared.
- Tests in `test/notebook.test.ts`. Specs: `main/acp/SPEC.md`,
  `spec/notebook.md`.

Deviations from the plan: instead of re-querying session state, the activity
is reconciled on prompt return and on WebSocket reconnect. The "empty step"
check counts content updates in the browser, because the server's update
counter also counts activity pings. A failed pi run is reported as a prompt
error by pi-acp, since ACP has no "error" stop reason.
