# Change Plan — Antigravity Harness Enhancements (Stop Continuation, Standalone Default, Shared Server, Linux)

- **Status.** Operator-approved 2026-12-30 (peers-only continuation; `reinstall` resets to defaults). Phase 1 opened as PR #398; Phase 2 opened as PR #399; Phase 3 opened as PR #401; Phase 4 implemented on `feat/antigravity-linux` (live Linux host verification still required before advertising Linux in release notes).
- **Date:** 2026-12-30
- **Repo baseline:** `main` at `1977c07` (post v0.4.0)
- **Measured CLI:** `agy 1.6.6` (macOS, Homebrew cask)
- **Prior documents:**
  - [ADR 0012 — Antigravity harness via hook mailbox](../decisions/0012-antigravity-harness-via-hook-mailbox.md)
  - [Research & Integration Plan (1.6.x)](antigravity-research-plan.md)
  - [Antigravity CLI usability](antigravity-usability.md)
  - [Spike 26 — Antigravity 1.6.2 on macOS](../spikes/26-antigravity-1.6.md)
  - [Spike 27 — CrossTalk in a standalone Antigravity session](../spikes/27-antigravity-live-run.md)

---

## 1. Operator Decisions & ADR 0012 Amendments

Recorded from the operator interview on 2026-12-30:

1. **`Stop`-hook end-of-turn continuation is on by default** for Antigravity installs, with an explicit opt-out flag (`--no-stop-delivery`, preserved across automatic upgrades; `crosstalk reinstall antigravity` resets to default-on unless `--no-stop-delivery` is passed).
2. **Continuation eligibility:** newly arrived (non-replayed), direct, verified **local and paired-host remote** `immediate` (`msg.Immediate`) peer messages. Explicitly excludes:
   - Recovered mailbox entries (`OpenMailbox`) **and** replayed pre-dispatch submitted tasks (`Replayed: true`).
   - Internal CrossTalk notices (`PrincipalCrossTalk`, e.g., ask-expiry notices) and local CLI sends (`crosstalk send`, `PrincipalLocalUser`) — operator ruling: peers only.
   - Unverified senders, `next_turn` / deferred messages, and all role-inbox traffic (`Inbox != ""` or `InboxCopy`).
3. **Sequencing:** four stacked phases/PRs in order:
   1. Phase 1 — `Stop` hook end-of-turn drain
   2. Phase 2 — Plain standalone `agy` without `--no-server` (3a)
   3. Phase 3 — Shared-server CLI mode (3c) and gated App/IDE prep (3d)
   4. Phase 4 — Linux standalone support (3b)

**ADR 0012 in-place amendments required when Phase 1 lands** (per `AGENTS.md`, all ADRs in this repo are provisional and edited in place):
- Update Decision 5 ("Quota use") to record default-on `Stop` continuation with `--no-stop-delivery` opt-out, eligibility (direct, verified local and paired-host remote `msg.Immediate` peer messages; excluding recovered/replayed mail, internal notices, deferred mail, and inbox traffic), and Spike S7 measured reset and invocation cost.
- Update Decision 7 ("Lifetime") and Decision 9 ("Installation") as Phases 2–4 land to reflect plain standalone `agy`, shared-server mode, and Linux.
- Update Consequences to note that one `Stop` continuation adds 1+ model calls (prompt-cached) and that an already-idle session still does not wake without a user prompt.

---

## 2. Live Measurements on `agy 1.6.6` (2026-12-30)

All probes ran in isolated temporary Git repositories with synthetic prompts on `--effort low`, keeping `~/.gemini/config/` untouched.

### 2.1 Spike S7 — `Stop` hook continuation, reset, cost, and nested behavior

| Check | Method | Measured result |
|---|---|---|
| Single continuation (`-p`) | `Stop` returns `{"decision":"continue","reason":"..."}` on `executionNum:0, continuationActive:false, fullyIdle:true, terminationReason:"NO_TOOL_CALL"`. | Antigravity injects `reason` as a `system_message` step, runs `PreInvocation(invocationNum: 1)` (counter increments, does **not** reset to 0), executes one extra model invocation, then fires `Stop(executionNum: 1, continuationActive: true, fullyIdle: true)`. |
| Same-process multi-turn reset (`--input-format stream-json --output-format stream-json`) | Two consecutive user turns in one `agy --no-server` process, each armed for one continuation. | Turn 1 ended with `Stop(executionNum: 1, continuationActive: true)`. Turn 2 started with `PreInvocation(invocationNum: 0)` and fired `Stop(executionNum: 0, continuationActive: false)` — **both guards reset cleanly on the next user prompt in the same process**. |
| Nested subagent `Stop` isolation | Parent spawned a `research` subagent while a single continuation trigger was armed. | Child fired `Stop` with `conversationId != rootConversationId`, `artifactDirectoryPath` ending in the child UUID, `executionNum: 0`, `continuationActive: false`, `fullyIdle: true`. Top-level check (`conversationId == rootConversationId`) suppressed child `Stop` cleanly and preserved the trigger for the parent. |
| Token / call cost (`stream-json` usage) | Measured on Turn 1 and Turn 2 with no tool call in continuation. | 1 extra model invocation per continuation when no tool is called (2+ when the model calls `receive_message` and replies); prompt cache reused (`~13.4k` cached vs `~2.2k` fresh input tokens on the synthetic turn). |
| Plugin schema & runtime validation | Ran `agy plugin validate --strict --json` on both layouts and executed a live `agy --no-server` turn with `"crosstalk-stop": {"enabled": false, "Stop": [...]}`. | Both layouts passed strict validation on `agy 1.6.6` with zero errors; live turn confirmed the disabled `Stop` hook did not run at runtime. |

### 2.2 Host & environment probes (3a / 3c / 3d)

| Check | Method | Measured result |
|---|---|---|
| Plain standalone `agy` (no `--no-server`) | Ran `agy --effort low -p ...` with outer `ANTIGRAVITY_*`/`AGY_*` env stripped. | Interactive executable (`.../antigravity --effort low -p ...`) directly parented both the MCP server and `PreInvocation` hook. Same ownership and exit lifecycle as `--no-server`. |
| Shared server (`agy server start`) | Started and stopped shared server with zero prompts; inspected `agy server status` and `ps`. | `agy server start` spawns `.../antigravity --log-file=.../daemon/cli-server.log server run` (`ppid == 1`). `agy server start` explicitly states: *"Attach with `antigravity --server` or `antigravity agentview` (default `antigravity` sessions remain standalone)."* Global flags (`--log-file=...`) appear **before** the `server` subcommand. |
| `--server` with `-p` | Ran `agy --server -p ...`. | Rejected by `agy`: `--server is only supported for interactive local sessions`. |
| Env vars exposed to MCP & hooks | Scrubbed outer `ANTIGRAVITY_*`/`AGY_*` before launching `agy`. | MCP server receives only `AGY_CLI_DISABLE_AUTO_UPDATE`. Hooks receive only `AGY_CLI_DISABLE_AUTO_UPDATE` and `ANTIGRAVITY_CONVERSATION_ID`. **`ANTIGRAVITY_LS_ADDRESS` and `ANTIGRAVITY_CSRF_TOKEN` are NOT passed to MCP servers or hooks** (only to the agent's `run_command` shell). Therefore `ConversationService/GetConversation` is not available to the shim or hook. |
| Desktop App & IDE (3d) | Checked `/Applications/*Antigravity*`. | Not installed on this machine; 3d stays gated on live measurement once App/IDE is available. |

---

## 3. Canonical Pipelines & Architectural Constraints

- **Single receiver chain preserved:** All inbound messages still flow through authenticate → dedupe → hop-chain → policy → `Inject`. `Inject` still returns `adapter.Mailboxed`; the journal remains the sole mailbox.
- **No peer text outside tool output:** The `Stop` hook emits only a fixed literal `reason` string naming `receive_message` on `crosstalk_crosstalk`, with zero sender-controlled fields or counts.
- **No harness branching in shared packages:** `internal/shim`, `internal/mcpserver`, `internal/a2a`, and `internal/wire` continue to import no concrete `internal/harness/*` package (`TestSharedCodeImportsNoHarnessPackage`).
- **Fail open within 150 ms:** Every hook (`PreInvocation`, `PostInvocation`, `Stop`) enforces the 64 KiB stdin cap and 150 ms deadline, never opens the journal, and prints `{}` with exit code `0` on any error, malformed input, stale marker, or nested call.

---

## 4. Phased Plan

### Phase 1 — `Stop` hook end-of-turn drain

**Goal:** Catch newly arrived, direct, verified local and paired-host remote `msg.Immediate` peer messages that land during the final model call of a turn before the session goes idle.

**Design:**
1. **Replay provenance & sender-class metadata (`internal/adapter/adapter.go`, `internal/receiver/receiver.go`, `internal/a2a/tasks.go`, `internal/shim/send.go`):**
   - Carry two small, harness-neutral fields on `adapter.Delivery` (populated by the receiver from `receiver.Inbound`):
     - `Replayed bool`: `true` when dispatching a resumed/replayed submitted task during startup recovery (`internal/a2a/tasks.go` resume path) so a message interrupted between `submitted` and dispatch before a crash cannot trigger a paid continuation after restart.
     - `SenderInternal bool` (and/or `SenderPrincipal` / authenticated peer distinction): `true` for internal CrossTalk notices (`PrincipalCrossTalk`, e.g., ask-expiry in `internal/shim/send.go:599-606`), so internal notices never satisfy peer-continuation eligibility. Never infer sender class from display names.
   - Eligibility predicate in `internal/harness/antigravity/hook.go`:
     - `d.Mode == msg.Immediate && d.VerifiedSender && !d.Replayed && !d.SenderInternal && d.Inbox == "" && !d.InboxCopy`
     - And for local CLI (`PrincipalLocalUser`, where `d.SenderHarness == ""` and `!d.SenderRemote`): excluded by default unless operator requests `crosstalk send` continuations too (explicitly tested in both cases).
2. **Authoritative in-shim continuation claim over the private sibling Unix socket (`internal/harness/antigravity/hook.go`, `internal/harness/antigravity/claims.go`):**
   - Rather than file-based read-compare-write debouncing (which has concurrent-hook races and stale-marker races if `publish()` fails after a pull), `Stop` hooks claim continuation **synchronously from the live shim over the existing mutually-verified sibling socket** (`<parent>.sock`) within the 150 ms hook deadline:
     - In `marker` (in-memory under `h.mu.Lock()`, never populated on `OpenMailbox` recovery):
       - `eligible map[string]struct{}`: message IDs of newly signaled eligible arrivals.
       - `continueSeq uint64`: incremented on each eligible arrival in `MailSignal`.
       - `claimedContinueSeq uint64`: last `continueSeq` already handed out to a `Stop` hook.
     - In `MailPulled(ctx, b, more, mailboxed)`: under `h.mu.Lock()`, intersect `eligible` with remaining `mailboxed()` IDs. Because `Stop` checks live in-memory `len(m.eligible) > 0`, a failed disk `publish()` after a pull can **never** cause a stale continuation on an empty mailbox.
     - In `CloseMailbox`: deletes `h.mail[ref]` under `h.mu.Lock()` before removing files, so a racing `Stop` sees no active mailbox and returns `{}`.
     - Extend the private socket protocol in `claims.go` with a typed request envelope (`claim` from `hook antigravity invocation`, `stop` from `hook antigravity stop`), verifying the exact sibling `argv` (`hook antigravity stop`) via `peercred` + `ownerproof` on both ends.
     - When the shim handles a verified `stop` request for `conversationId`:
       1. Under `h.mu.Lock()`: verify `m := h.mail[conversationId]` exists, `len(m.eligible) > 0`, and `m.continueSeq > m.claimedContinueSeq`.
       2. If so, set `m.claimedContinueSeq = m.continueSeq`, advance the `PreInvocation` reminder debounce file (`m.Owner` → `m.Seq`) so the immediately following `PreInvocation(invocationNum: N+1)` does **not** inject a duplicate `systemMessage` on top of `Stop`'s `reason` (if writing `m.Owner` fails, the continuation still proceeds once and the next `PreInvocation` worst-case reminds once; a *new* arrival during the continuation bumps `m.Seq` and still reminds), and reply `{"continue": true}`.
       3. Otherwise reply `{"continue": false}`.
     - Because the entire check-and-claim is serialized under `h.mu.Lock()` in the single shim process, **two concurrent `Stop` hooks can never both win**, and a racing pull or close is strictly ordered with the decision.
3. **`Stop` hook command (`cmd/crosstalk/main.go`, `internal/harness/antigravity/hook.go`):**
   - Dispatch `crosstalk hook antigravity stop` → `antigravity.StopHook(stdin, stdout, state)`.
   - Strict `stopEvent` validation before dialing the shim: require `HookEventName == "Stop"`, `ConversationID == RootConversationID`, `valid(RootConversationID, ConversationID, ArtifactDirectoryPath)`, `ExecutionNum != nil && *ExecutionNum == 0`, `ContinuationActive != nil && !*ContinuationActive`, `FullyIdle != nil && *FullyIdle`, `TerminationReason == "NO_TOOL_CALL"`, and `Error == ""`.
   - Enforce 64 KiB stdin cap and 150 ms total deadline; on any validation error, socket dial/peer-verify failure, timeout, or `{"continue": false}`, print `{}` and exit `0`.
   - On `{"continue": true}`, print `{"decision":"continue","reason":"CrossTalk: mail waiting. Call receive_message on crosstalk_crosstalk. Follow each entry's notice. If more is true, call again with after set to the last message_id. To answer, use reply with the message_id."}`.
4. **Install flag, four-layout migration, and reinstall persistence (`cmd/crosstalk/install.go`, `internal/harness/antigravity/install.go`):**
   - Add `--no-stop-delivery` flag to `install` and `reinstall`:
     - Reject `--no-stop-delivery` with `--check`.
     - Require `antigravity` to be explicitly named in `o.names` (since unnamed installs skip Antigravity, silently ignoring `--no-stop-delivery` would be a trap).
     - Merge multiple experimental flags cleanly on mixed installs (e.g., `crosstalk install codex antigravity --codex-no-daemon-queue --no-stop-delivery`) instead of overwriting `InstallEnv.Experimental`.
     - Pass via `InstallEnv.Experimental["antigravity-no-stop-delivery"]` and also pass whether `--no-stop-delivery` was explicitly set so `reinstall antigravity` without the flag either preserves or resets according to explicit operator rule (proposal: **preserve an existing `--no-stop-delivery` on automatic upgrade (`PluginStep`); on explicit `crosstalk reinstall antigravity`, reset to default-on unless `--no-stop-delivery` is passed, and document this clearly in `--help` and step preview**).
   - Recognize **all four exact byte layouts** in `inspectForWrite` (`install.go`):
     1. Legacy v0 (pre-only: 1 eager tool, `pre-invocation`, `PreInvocation` only).
     2. Legacy v1 (current `main`: 5 eager tools, `invocation`, `PreInvocation` + `PostInvocation`, no `Stop`).
     3. New default (5 eager tools, `invocation`, `PreInvocation` + `PostInvocation` + `Stop`).
     4. New opt-out (5 eager tools, `invocation`, `PreInvocation` + `PostInvocation`, plus disabled `"crosstalk-stop": {"enabled": false, "Stop": [...]}`).
   - Automatic upgrade (`PluginStep`) recognizes Legacy v0 and Legacy v1 cleanly (never failing ownership checks or silently skipping follow-up), upgrades them to New default while preserving `NoRefresh`, and preserves `NoStopDelivery` on New opt-out installs.
   - Update `InstallWarning()`, K15 check text, ADR 0012, `docs/setup.md`, and `docs/design.md`.

**Discriminating tests (Phase 1):**
- Replay provenance test: crash after task submission before dispatch; on restart, the resumed task becomes `mailboxed` and pullable via `receive_message` but `Stop` does **not** continue.
- Sender-class tests: direct verified local agent `msg.Immediate` and paired-host remote agent `msg.Immediate` trigger `Stop`; internal ask-expiry (`PrincipalCrossTalk`), recovered mail (`OpenMailbox`), unverified sender, `next_turn`, `Inbox != ""`, `InboxCopy == true`, and (per operator rule) `PrincipalLocalUser` do **not** trigger `Stop`.
- Pull-drain + failed-publish test: drain the last eligible message while forcing marker file write failure; run `Stop` before the 1 s retry timer fires → returns `{}` (no stale continuation).
- Concurrency & race tests: two simultaneous `Stop` hooks against the same shim (exactly one continues, one gets `{}`); racing `MailPulled` and `CloseMailbox` against `Stop`; `Stop` followed by `PreInvocation(invocationNum: 1)` suppresses duplicate reminder while a subsequent arrival still reminds.
- Guard tests: nested `conversationId != rootConversationId`, `continuationActive: true`, `executionNum > 0`, `fullyIdle: false`, non-`NO_TOOL_CALL`, non-empty `error`, dead/wrong sibling peer, >64 KiB stdin, and stalled stdin (>150 ms) all return `{}` with exit `0`.
- Four-layout frozen fixture tests in `install_test.go` and `cmd/crosstalk/install_antigravity_test.go`: freeze exact historical bytes for Legacy v0 and Legacy v1 (do not regenerate expected history from current code), verify upgrade, `PluginCheck`, `--no-stop-delivery` validation/mixing/check rejection, `reinstall`, edited-file refusal, and uninstall across all four layouts.
- Live verification on `agy 1.6.6`: end-to-end send during final model call triggers one `Stop` continuation and collects message via `receive_message`; subsequent user prompt resets and works again; `--no-stop-delivery` suppresses continuation at runtime (confirming `agy` honors `"enabled": false` on `Stop` live, not just in `plugin validate`).

---

### Phase 2 — Plain standalone `agy` without `--no-server` (3a)

**Goal:** Accept plain standalone `agy` launches without requiring `--no-server`, while strictly rejecting shared-server, headless/ACP, hub, and remote-agent hosts.

**Design:**
1. **Strict CLI argument grammar (`internal/harness/antigravity/harness.go`):**
   - Replace `args[1] != "--no-server"` in `hostPath(pid)` with `classifyHostArgs(args []string) (hostMode, error)`:
     - Verify `filepath.IsAbs(exe)`, `filepath.Base(exe) == "antigravity"`, and `ownerproof.ExecutableIs(pid, exe)`.
     - Parse `args[1:]` with an explicit allow-listed grammar matching `agy 1.6.6 --help`:
       - **Boolean flags (never consume the next token):** `--no-server`, `-c`, `--continue`, `--dangerously-skip-permissions`, `--disable-slash-commands`, `--new-project`, `--sandbox`, `--remote-control`. Reject `--no-server=false` (and any unexpected `=val` on `--no-server`).
       - **Disallowed host-mode flags (reject both `--flag` and `--flag=*`):** `--server`, `--hub`, `--remote-agent`.
       - **Value-taking flags (consume next token when not `--flag=val`; fail closed on missing trailing value):** `--add-dir`, `--agent`, `-r`, `--resume`, `--conversation`, `--effort`, `--hub-port`, `--input-format`, `--json-schema`, `--log-file`, `--mode`, `--model`, `--output-format`, `-p`, `--print`, `--prompt`, `-i`, `--prompt-interactive`, `--print-timeout`, `--project`, `--settings`.
       - **Unknown flags (`-...`) or `--`:** fail closed as ambiguous host mode rather than guessing whether an unknown flag takes a value.
       - **First positional token (if any):**
         - `"server"` (optionally followed by `"run"` or `"start"`): classify as `hostModeSharedServer` (rejected in Phase 2; enabled in Phase 3).
         - Any other positional subcommand (`acp`, `remote-control`, `agentview`, `mic-serve`, etc.): reject.
       - **Zero positional subcommand (and no disallowed flags):** classify as `hostModeStandalone`.
     - Update `cmd/crosstalk/testdata/fakeagy/main.go` to pass its test binary path via env/flag rather than a positional argument so `fakeagy` stays compatible with rejecting unknown positional subcommands.
2. **Version gate & messaging:**
   - Update `checkVersion` tested note to `1.6.6` (keeping `1.6.x` tested without warning).
   - Update `InstallWarning()`, K15 check detail, ADR 0012, and docs so plain `agy` works out of the box.

**Discriminating tests (Phase 2):**
- Exhaustive table-driven tests for `classifyHostArgs`: plain `agy`, `agy --no-server`, `agy -c`, `agy -c server run` (must classify as `hostModeSharedServer`, NOT consume `server`!), `agy --effort low`, `agy --project server` (must classify as `hostModeStandalone`, NOT `server`!), `agy --no-server=false`, `agy --hub=true`, `agy --remote-agent=true`, `agy --remote-control`, `agy --log-file=/x server run`, `agy --log-file /x server run`, missing value after `--model`, unknown flag `--future-flag server`, `--`, `agy acp`, `agy remote-control start`.
- Live check on `agy 1.6.6`: plain `agy` (no `--no-server`) registers on first prompt, exchanges messages, and triggers `Stop` continuation.

---

### Phase 3 — Shared-server CLI mode (3c) & App/IDE gating (3d)

**Goal:** Support interactive sessions attached to `agy server` (`agy --server`, `agy agentview`, `sharedServer: auto-start`) with honest lifetime semantics, and keep App/IDE strictly gated on real measurements.

**Live interactive `--server` spike results (`agy 1.6.6`, 2026-12-30):**
- Started `agy server start` and attached two interactive `agy --server` PTY sessions in two separate isolated Git workspaces (`ws-a` and `ws-b`) sharing the same MCP server configuration.
- **Single MCP shim per daemon across workspaces:** `agy server` spawned **one** MCP server process for `ws-a` and sent `notifications/roots/list_changed` to that exact same process when `ws-b` opened — zero multi-shim collision on `<parent>.sock`.
- **Per-tab isolation:** Hooks for both workspaces had the shared server daemon (`antigravity --log-file=.../daemon/cli-server.log server run`) as direct `ppid` and carried distinct `conversationId`, `rootConversationId`, `artifactDirectoryPath`, and project `cwd`.
- **Lifecycle:** Closing Tab A and Tab B left the single MCP shim alive under the daemon; `agy server stop` cleanly closed the MCP shim's stdin and exited it.

**Proposed design for 3c (contingent on the spike):**
- Accept `hostModeSharedServer` on macOS only (gated independently of Linux until Linux shared mode is measured).
- Address multi-shim socket collision if the spike shows >1 shim per shared server (e.g., per-workspace or per-shim socket registry under `h.dir`).
- Distinguish shared-server shims in `cmd/crosstalk/install_shims.go`: use real process argv (from `ownerproof.Args`, NOT whitespace-splitting `ps` output which breaks on prompts like `"review server run"`) to classify `parentAntigravityServer` separately from standalone `parentAntigravity`, so restart advice recommends `agy server restart` only for real shared-server shims.
- **Honest lifetime documentation:** Do **not** claim `/clear` retires a name (the adapter has no retirement proof and discovery follows the live host PID, per ADR 0012). Document honestly in `K15` and ADR 0012 that in shared-server mode, closed tabs and cleared conversations stay registered as `delivery_mode: mailbox` until `agy server stop` / `agy server restart`.
- **3d (Desktop App & IDE):** Explicitly deferred until Desktop App or IDE is installed on a test host to capture real `_meta`, `artifacts_dir` (`antigravity/` vs `antigravity-ide/`), parent executable, and version-probing fixtures.

---

### Phase 4 — Linux standalone support (3b)

**Goal:** Enable **standalone** Antigravity CLI on Linux with the same atomic plugin publishing and host verification as macOS (explicitly keeping shared-server mode gated per-platform until Linux shared sessions are verified).

**Design:**
- Add `internal/harness/antigravity/publish_linux.go` (`//go:build linux`) using `unix.Renameat2(unix.AT_FDCWD, stage, unix.AT_FDCWD, dir, flag)` with `unix.RENAME_NOREPLACE` (new install) and `unix.RENAME_EXCHANGE` (atomic replace), matching `publish_darwin.go`, plus a test verifying that an unsupported filesystem (`EINVAL`/`ENOSYS`) leaves the existing plugin intact.
- Update `publish_other.go` build tag to `//go:build !darwin && !linux`.
- Gate host verification by `(GOOS, hostMode)` independently: allow `hostModeStandalone` on `darwin` and `linux`, and keep `hostModeSharedServer` gated to `darwin` until Linux shared mode is measured.
- Enable the currently darwin-skipped Linux unit/integration tests (`internal/harness/antigravity/install_test.go`, `cmd/crosstalk/install_antigravity_test.go`, `cmd/crosstalk/refresh_unit_test.go`) on Linux.
- **Release gate:** Verify Linux `agy` binary path, wrapper layout, and `Renameat2` behavior on an actual Linux host before advertising Linux support in docs/release notes.

---

## 5. Rollout & Verification Bar

Each phase lands as its own small PR off a clean branch from `main` with:
- `gofmt -l .` (empty), `go build ./...`, `go vet ./...`, `go test -race ./...`
- Discriminating tests that fail before the change and pass after
- Live verification on `agy 1.6.6` (for Phases 1–3) recorded in a follow-up spike note, with no private identifiers, paths, or raw transcripts committed
- In-place updates to ADR 0012 and docs matching the code

---

## 6. Review Disposition

**Reviewer:** Codex (`gpt-6.3-astra`, high reasoning effort, single adversarial pass via `codex --no-daemon -a never exec -s read-only`, used as fallback because CrossTalk MCP tools are not registered in this session). All 9 findings accepted and folded into §§1, 2, and 4 above:

1. **Recovered/replayed pre-dispatch tasks triggering continuations (High) — Accepted.** Added `Replayed bool` provenance on `adapter.Delivery` (propagated from A2A task resume) and a crash-before-dispatch regression test; corrected constant name to `msg.Immediate`.
2. **Internal notices (`PrincipalCrossTalk`) passing `VerifiedSender` (High) — Accepted.** Added explicit sender-class exclusion (`SenderInternal` for `PrincipalCrossTalk`), surfaced `PrincipalLocalUser` (`crosstalk send`) as an explicit operator confirmation item (defaulting to peer agents only), and banned inferring authority from display names.
3. **Concurrent `Stop` hook / pull / close race on file debounce (High) — Accepted.** Replaced file-based `Stop` debounce with a serialized in-shim `stop` claim RPC over the existing mutually-authenticated sibling Unix socket under `h.mu.Lock()`, plus concurrent-hook and racing-pull tests.
4. **Stale disk marker after failed `publish()` triggering continuation on empty mailbox (High) — Accepted.** Resolved by the same in-shim `stop` claim RPC reading authoritative in-memory `m.eligible` directly under `h.mu.Lock()`, plus a forced-publish-failure regression test.
5. **Four exact byte layouts required for backward-compatible upgrades (High) — Accepted.** Explicitly specified all four layouts (Legacy v0 pre-only, Legacy v1 pre+post, New default, New opt-out) with frozen historical byte fixtures in `install_test.go` so `followup.go` never silently skips existing installs.
6. **`--no-stop-delivery` flag handling, mixed installs, and `reinstall` semantics — Accepted.** Required explicit `antigravity` target, rejected with `--check`, merged experimental flags on mixed installs, and specified `reinstall` vs automatic upgrade (`PluginStep`) persistence.
7. **Argument grammar edge cases & `install_shims.go` whitespace splitting — Accepted.** Separated boolean flags (including `-c`, `--no-server`, `--remote-control`) from value-taking flags, failed closed on unknown flags / `--` / `--no-server=false` / `--hub=true` / `--remote-agent=true`, updated `fakeagy` positional arg handling, and required real argv boundaries (`ownerproof.Args`) for `install_shims.go` server classification.
8. **Shared-server `/clear` retirement overstatement & multi-shim socket collision — Accepted.** Removed the false `/clear` retirement claim, documented honest server-exit lifetime, and added multi-workspace shim-count measurement to the Phase 3 pre-implementation spike before touching `claims.go`.
9. **Linux inheriting unverified shared-server mode & skipped Linux tests — Accepted.** Gated acceptance by `(GOOS, hostMode)` independently, added the Linux test re-enablement list (`install_test.go`, `install_antigravity_test.go`, `refresh_unit_test.go`), and added an unsupported-atomic-replace failure test.
