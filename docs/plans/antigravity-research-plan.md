# Research & Integration Plan: Antigravity Harness (`agy` 1.6.x)

- **Status.** The operator approved the revised standalone build on 2026-12-22. The local implementation passed the signed-in global plugin trial and verified exchanges with Claude Code, Codex and Antigravity. [Spike 26](../spikes/26-antigravity-1.6.md) records the research. [Spike 27](../spikes/27-antigravity-live-run.md) records the live result and open release gates. The gap inventory in §2 describes the baseline before implementation. The [approved usability extension](antigravity-usability.md) supersedes the first build's manual registration, single eager tool and nested access policy below.
- **Date:** 2026-12-22
- **Repo baseline:** `main` at `a17f061` (post Pi slice 9, `mcpserver.Version = "0.3.0"`)
- **Installed CLI:** `agy 1.6.2` (`/opt/homebrew/bin/agy`, macOS)
- [Review disposition](#10-review-disposition) covers the independent reviews of the original draft and the revised scope.
- **Prior documents:**
  - [ADR 0012 — Antigravity harness via hook mailbox](../decisions/0012-antigravity-harness-via-hook-mailbox.md) (already edited in place to adopt R191 mark-on-pull in decision 3; remaining in-place edits listed in §7)
  - [Superseded plan for 1.5.0](antigravity-harness.md)
  - [Spike 12: Antigravity CLI as a CrossTalk harness](../spikes/12-antigravity-cli.md) (measured on `agy 1.5.0`)
  - [ADR 0028 — Codex no-daemon queue wake](../decisions/0028-codex-no-daemon-sessions-get-an-experimental-opt-in-queue-wake-the-journal-stays-the-mailbox.md) (shared mark-on-pull contract)
  - [ADR 0035 — Pi harness embedded extension](../decisions/0035-pi-harness-ships-as-an-embedded-pi-extension-that-registers-the-mcp-server.md) (packaging and `PluginUpdater` precedent)

---

## 1. Purpose and scope decisions

This plan refreshes the 2026-11-04 Antigravity proposal against CrossTalk at `a17f061` and `agy 1.6.2`. See section 10 for the disposition of the follow-up design review.

**Explicit scope decisions:**
- **Documented MCP + hook surfaces only.** No `agy agentapi`, no `agy acp` driving, no `-p` driving, no Remote Control scripting, no keystrokes.
- **No peer text outside tool output.** Hooks emit only fixed literal pointers with zero sender-controlled fields; message bodies arrive solely via `receive_message` tool output with `msg.PeerNotice`.
- **First build.** Explicit installation on macOS, verified standalone sessions and `PreInvocation` reminders only. Defer `--announce` and `--stop-delivery`. Ordinary tool calls during an active turn can still consume quota.
- **No premature sharing with Gemini CLI (#276 precondition / #274).** Keep marker and hook helpers inside `internal/harness/antigravity`. Extract shared helpers only when Gemini CLI (#274) starts and demonstrates what is actually common.
- **macOS only.** No Linux claim and no `antigravity-linux` leg in this plan (no Linux `agy` behaviour is measured).
- **Compat CI (ADR 0029).** Live Antigravity round trips require a Google account and quota, and `agy` is installed here via Homebrew cask rather than npm. Compat CI is **excluded** for live legs (or limited to credential-free checks only, if added later). Add no untested workflow leg.
- **Issue #382 is tracked separately** (see §9); it is not bundled into this harness plan.

---

## 2. Verified CrossTalk state (`main` at `a17f061`)

### 2.1 Already built and reusable without redesign

| Capability | Location | Verified behaviour |
|---|---|---|
| `adapter.Mailboxed` | `internal/adapter/adapter.go:22-35` | Included in `Injectable()`. |
| `adapter.MailSignaler` | `internal/adapter/adapter.go:87-93` | Optional; called by `receiver.mailSignal` under `r.pullMu` only after `mailboxed` commits and state is re-checked (`internal/receiver/receiver.go:690-702`). **Note:** receiver discards its returned error. |
| `adapter.PullSignaler` | `internal/adapter/adapter.go:95-103` | Optional; called by `Receiver.Pull` under `r.pullMu` with `more` and `mailboxed func() ([]string, error)` (`internal/receiver/mailbox.go:156-173`). **Note:** receiver discards its returned error. |
| R191 pull state machine | `internal/receiver/mailbox.go:50-63,156-324` | `MailboxStates` includes `mailboxed` and `delivered`; `Admitted` includes `mailboxed`, `delivered`, `confirmed`; `Pull` marks `mailboxed` → `delivered`, re-returns `delivered` once with `possibly_seen: true` and marks `confirmed`, computes `more`, and restarts inform routes. |
| `Confirm` / `not_collected` | `internal/receiver/mailbox.go:131-144`, `internal/shim/send.go:731-774`, `internal/shim/shim.go:31` | `reply` to an unpulled `mailboxed` entry returns `not_collected`; `reply` to a `delivered` entry marks it `confirmed` **before** later route checks. |
| `harness.Noticer` | `internal/harness/harness.go:117-121`, `internal/shim/send.go:946-969` | `Shim.Mailbox` attaches `me.Notice` per pulled entry from `entryNoticeClass(e)`. |
| A2A outcome mapping | `internal/a2a/mapping.go:227-253` | `outcome()` maps `Mailboxed` to `TaskStateWorking` for asks and `TaskStateCompleted` for informs, while delivery metadata stays `mailboxed`. Matches ADR 0012 decision 3. |
| Reply & remote-reply evidence | `internal/shim/send.go:401-402,857`, `internal/shim/remote_reply.go:145` | `Mailboxed` counts as delivery evidence and attaches `hintMailboxed`. |
| Journal retention (partial) | `internal/journal/journal.go:188-193` | `unresolved()` already retains `StateMailboxed` and `StateDelivered` for `TypeDedupe` and `TypeTask`. (See §9 for issue #382.) |
| Server instructions | `internal/mcpserver/server.go:27-34,118` | Always-present `Instructions` string already exists on the MCP server. |
| Refresh handoff | `internal/mcpserver/handoff.go:105`, `internal/mcpserver/server.go:372-390` | In-place refresh (ADR 0030) already carries the original `RequestContext`, so refresh tests do **not** prove cold-resume behaviour. |
| `registry.RoleSubagent` | `internal/receiver/receiver.go:476`, `internal/mcpserver/server.go:636`, `internal/mcpserver/claims.go:151` | Persisted claim ownership role; **distinct** from per-call nested invocation detection and must be left untouched. |
| Architecture guard | `internal/shim/arch_test.go:12-42` | Enforces that `internal/shim`, `internal/mcpserver`, `internal/a2a`, and `internal/wire` import no `internal/harness/<name>`. |

### 2.2 Remaining core gaps for Antigravity

| # | Location | Gap | Required change |
|---|---|---|---|
| 1 | `internal/adapter/adapter.go:39-44` | Only `Claude`, `Codex`, `OpenCode`, `Pi`. | Add `Antigravity Harness = "antigravity"`. |
| 2 | `internal/msg/notice.go:28-41` | `PeerNotice` names only Claude Code, Codex, OpenCode, Pi. | Add `case "antigravity": name = "Antigravity"`. |
| 3 | `internal/a2a/server.go:729-742` | `ValidateAttested` allow-list accepts only `claude`, `codex`, `opencode`, `pi`. | Add `adapter.Antigravity`. |
| 4 | `cmd/crosstalk/install_shims.go:33-60,190-198` | `classifyShimParent` and `shimGroupText` know daemon, app-server, claude, opencode, pi, other. | Add `parentAntigravity` classification and restart hint based on S4 findings. |
| 5 | `cmd/crosstalk/main.go:114-129,216-222` | `harnesses()` lists `{cx, oc, ph, cl}`; `runHook()` handles only `codex session-start`. | Register `antigravity` in `harnesses()` and dispatch `crosstalk hook antigravity <event>`. |
| 6 | `internal/harness/harness.go`, `internal/mcpserver/resolve.go:13-20`, `internal/mcpserver/server.go:906-924` | No per-call restricted/nested flag. Filtering after `Pull` already mutates state, and a nested `reply` confirms before later route checks. | Carry a per-call restriction flag on the resolved caller (never on `Agent` and never overloading `registry.RoleSubagent`), and **reject both `receive_message` and `reply` before backend access** in `boundTool`. |
| 7 | `internal/shim/agent.go:180-184`, `internal/mcpserver/server.go:600-612`, `internal/receiver/mailbox.go:399-404` | `harness.Bind` runs *before* the journal opens, and `Recover` restores mailbox entries later. | Add a post-`Recover` marker reconciliation hook before serving traffic (without calling `Pull`), plus cleanup on retirement while ownership is held. |
| 8 | `internal/receiver/mailbox.go:146-167,300-324`, `internal/shim/send.go:946` | The receiver marks the page before the shim adds notices. S2 demonstrated loss of the middle of a large result. | Enforce the encoded page bound in §4.5 before changing delivery or reply state. |
| 9 | `internal/mcpserver/server.go:976-1047` | Interactive startup can race server initialization. | Configure eager loading on the plugin. Leave shared tool declarations unchanged. |
| 10 | `cmd/crosstalk/install.go`, `cmd/crosstalk/followup.go` | Auto-selection includes all detected installers and upgrades start with fresh options. | Require explicit selection for setup. Keep existing installs visible to checks, upgrades and removal. Preserve name, permission and refresh choices. |
| 11 | Full harness-name sweep (Go + non-Go) | Go: `internal/mcpserver/server.go:934`, `cmd/crosstalk/docs_test.go:200,244,283`, `cmd/crosstalk/install_test.go:436`. Non-Go: `plugins/crosstalk/skills/crosstalk/SKILL.md`, both `plugin.json` files, `plugins/crosstalk/README.md`, `README.md`, `docs/{setup,faq,how-it-works,index,why,examples,contributing,design}.md`, `scripts/harness-compat.sh`, `scripts/harness-compat-live.sh`, `.github/harness-compat.json`, `.github/workflows/harness-compat.yml`. | Dedicated docs/sweep slice (Pi needed follow-up #346 for these lists). Keep compat workflow untouched if excluded. |

### 2.3 Alignment with ADR 0012 (corrected)

ADR 0012 **decision 3 already adopts R191 mark-on-pull** (`mailboxed` → `delivered` → `confirmed`, "No `collecting` state and no evidence-based settlement are built"). The stale `collecting`/`Settle`/`SeenSince` design lives only in the older 2026-11-04 plan ([antigravity-harness.md](antigravity-harness.md)), not in ADR 0012.

The design keeps the existing mark-on-pull rule and `adapter.MailSignaler` and `adapter.PullSignaler` interfaces. The provisional decision record now reflects these two changes.
- The reminder contains no count or sender-controlled data.
- A completed inform task records durable handoff. Its delivery metadata stays `mailboxed`.

---

## 3. Evidence status (`agy 1.5.0` → `1.6.2`)

| Fact | Status / Source |
|---|---|
| `root_conversation_id` on MCP `tools/call` `_meta` | **Documented** in installed `agy changelog`. |
| Plugin server name | [Spike 26](../spikes/26-antigravity-1.6.md) observed `mcp_crosstalk_crosstalk_probe_ping` reaching the plugin. Only the separate plain workspace server required confirmation under the session’s exact tool grant. The global collision case is still open. |
| Hook fields including `systemMessage` and `invocationNum` | The bundled `hooks.md` describes them. S2 and S6 confirmed the nested object and failure handling. |
| `agy plugin`, `agy mcp add`, `agy server`, `agy conversations`, `agy agentview`, `agy acp` subcommands | **Verified** on installed `agy 1.6.2` via `--help`. |
| `ConversationService` HTTP+JSON (`CreateConversation`, `ListConversations`, `GetConversation`, `UpdateConversation`, `DeleteConversation`) | **Documented** in bundled `conversations` skill. No method injects a message into an existing running conversation. |
| Structured tool output per-step limit | S2 showed a middle truncation even with eager loading. The exact cutoff is unmeasured. |
| Local config state (checked outside sandbox by Claude reviewer) | `~/.gemini/config/mcp_config.json` is 0 bytes; no global `hooks.json`; no `~/.gemini/config/plugins/`; `agy plugin list` is `[]`; `agy mcp list` is empty; `settings.json` is 134 bytes (unread). |
| `sharedServer` default | [Google’s command reference](https://antigravity.google/docs/cli/reference/) lists `off`. The measured default client owned the tool process while the shared server was inactive. |
| Conversation identifiers and `artifacts_dir` in MCP `_meta` | Observed on parent and child calls through the same plugin process in spike 26. |
| `antigravity/alwaysLoad` tool annotation | The installed changelog documents it. The same changelog explains background tool loading in interactive sessions. Neither that annotation nor eager configuration can be assumed to guarantee a first-turn call. |

---

## 4. Proposed architecture

### 4.1 Identity, positive top-level proof, and subagent isolation (`internal/harness/antigravity`)
- **Positive top-level evidence required:**
  - Require `_meta["antigravity.google/root_conversation_id"]` **and** `_meta["antigravity.google/conversation_id"]` to both be present and valid (format check, not merely non-empty).
  - A caller carrying **only** `root_conversation_id` (missing `conversation_id`), missing either key, or carrying malformed values is **ambiguous** — fail closed (do **not** treat as top-level).
  - When both are present, valid, and equal → top-level caller for `root_conversation_id`.
  - When both are present, valid, and differ → **nested** caller (per-call flag, distinct from `registry.RoleSubagent`).
- **Path verification for CLI-only boundary:**
  - Require an absolute artifact path ending in the exact components `antigravity-cli/brain/<current conversation identifier>`. Reject mismatched identifiers, traversal and similarly named directories. Apply the same rule to the hook's `artifactDirectoryPath`.
- **Refuse before backend access:**
  - Carry the per-call restricted/nested flag on `mcpserver.caller` (never on `Agent`).
  - In `boundTool` (`internal/mcpserver/server.go:906–924`), refuse nested `receive_message` and `reply` immediately after resolving the caller, before `s.agent`. Missing evidence must leave the call unbound. Test that a child calling first cannot create a descriptor or journal, restore mail or consume a notice.
- **Unbound exposure note:**
  - `list_agents` remains callable by unbound clients (`internal/mcpserver/discovery.go:77-121`), so App 2.0 / IDE sessions sharing `~/.gemini/config/` can see local and paired agents. Document this explicitly if shared placement is used.
- **Session lifetime & `HarnessPID`:**
  - Identify the actual parent executable path before probing `--version` (noting `agy server status` reports client/server version skew; `pi/version.go` only parses a supplied string).
  - A lifetime test must compare closing the terminal, closing the server and reopening the same root. The shared-server probe survived client closure in spike 26.
  - Keep `Supersession` off. Prove standalone mode from measured process evidence before binding. Reject shared and ambiguous hosts in the first build. A parent executable name alone cannot distinguish these modes. If reliable discrimination fails, revisit this gate before implementing identity.
- **Version gate:** `TestedMajors = []int{1}`, `TestedMinors = []string{"1.6"}`.
- **Name & discovery:** `CROSSTALK_NAME` from MCP env if set and free, else `antigravity-<cwd basename>-<8 hex>`. Descriptor-only `Discover`.

### 4.2 Server name and permissions
- The plugin named `crosstalk` with server key `crosstalk` exposed `crosstalk_crosstalk` in the live workspace test. Use that server name for the plugin reminder, permission checks and ownership record.
- The exact tool rule `mcp(crosstalk_crosstalk/probe_ping)` let the plugin call through while the plain workspace server required approval. Never grant `mcp(crosstalk/*)` for the plugin.
- Defer automatic grants. Setup, checks, refresh and removal leave permission settings byte-identical. The operator may need to approve calls. Unattended sessions can stall. Before introducing automatic grants, run a signed-in global collision test. Refuse a conflicting registration under the fully prefixed name.

### 4.3 Delivery, marker lifecycle, cold resume, and debounce
- **`Inject`:** Validates target and returns `adapter.Mailboxed` (no external write; journal is the mailbox).
- **Pointer text (fixed literal, count-free, zero peer/sender fields):**
  `CrossTalk: message(s) waiting. Call the MCP tool receive_message on server crosstalk_crosstalk.`
  Keep `adapter.MailSignaler` unchanged (no pending-count callback).
- **Marker file.** The shim writes `~/.local/state/crosstalk/antigravity/<agent_id>` by atomic rename with owner-only read and write permissions. The shape below uses illustrative process identifiers and a start time.
  ```json
  {"Owner": "<registration UUID>", "Seq": 7, "Pending": true, "Shim": {"PID": 12345, "PPID": 12344, "Start": "2026-12-22T00:00:00Z"}}
  ```
  - **Owner.** The registration identifier selects a fresh sequence file. A prior process cannot suppress a fresh mid-turn arrival after restart.
  - **Write failures.** A failed marker update schedules a one-second retry with the latest state. Closing the registration stops retries.
  - **Cold resume (replaces missing `Recover` hook):**
    - `harness.Bind` runs *before* the journal opens (`internal/mcpserver/server.go:600-612`), and `Recover` restores mailbox entries later (`internal/receiver/mailbox.go:399-404`).
    - Add a post-`Recover` reconciliation step in `internal/shim/agent.go:180-184`, **before serving traffic**, that reads pending `mailboxed` entries **without calling `Pull`** and writes the marker with `pending: true` (or clears it if empty).
    - **Cold resume.** A fresh process ignores the old marker. Its first CrossTalk call restores the binding. Document manual `list_agents` or `receive_message` after resume. Verify both clean quit and crash.
    - Remove the marker and sequence file on close while ownership is held.
- **Future continuation experiment, outside the first build**
  - Defer both `--stop-delivery` and `--announce`. Do not install these hooks or accept these flags yet.
  - If pursued later, track only identifiers of newly signaled direct, verified local `immediate` messages in memory. Intersect them with remaining mailboxed identifiers after each pull. Recovered mail, remote senders, deferred messages and all inbox traffic are ineligible. Test that pulling the only eligible message leaves no continuation for remaining remote mail.
  - A stale marker whose shim PID is dead or whose `started_at` mismatches must never trigger continuations.

### 4.4 Hook program: `crosstalk hook antigravity <event>`
- Stateless, never opens the journal, 64 KiB stdin cap, 150 ms internal timeout (`hooks.json` `timeout: 2`), always exits `0` with `{}` on parse error, panic, missing file, dead/mismatched shim PID, ambiguous/nested hook input, or timeout.
- **Hook identity.** Check the current and root identifiers, artifact directory, invocation number, parent process and shim start time independently. Return `{}` for nested or ambiguous calls.
- A hook never settles mail. The installer checks file ownership and the handshake independently.
- The sequence file is `~/.local/state/crosstalk/antigravity/<Owner>`. Only a verified top-level invocation writes it.
- **`PreInvocation`.** Use the nested `systemMessage` object measured in S2. Remind only when mail is pending and the invocation counter is zero, the marker owner changed or the sequence advanced. Zero recurs on return from delegation in spike 26. Allow another reminder in that case if mail is still pending. Test the parent, child and resumed parent sequence with and without an intervening pull.
- **Future `Stop` test only.** Require a pending eligible message, `continuationActive == false`, `executionNum == 0`, `terminationReason == "NO_TOOL_CALL"`, empty error and `fullyIdle == true`. Missing evidence must suppress continuation.

### 4.5 Tool output bound
- `Receiver.Pull` currently returns every matching entry when `limit <= 0` and marks the whole page `delivered` before the client sees it.
- S2 returned 7,796 encoded bytes intact and replaced the middle of a 20,585-byte result with a file reference. Start with a conservative 7,000-byte limit on the complete encoded result for this harness. Check this choice with dense and escaped text. Include the delivery state, possible second delivery, notices, wrapper and `more`. A text length limit alone cannot enforce this.
- Fit entries in the existing pull critical section before restarting routes or marking any entry. Reuse the shim's mailbox rendering for sizing. Return `more` when the byte limit omits any eligible entry, even if only unreachable entries remain. Keep the pending marker tied to actual mailboxed identifiers. Include all per-entry trust notices. Retain unrelated queued session notices for the next uncapped call.
- Reject oversized arrivals with `too_large` at admission before a route or signal. Budget for redelivery with `possibly_seen`. For an older or outbound entry that cannot fit by itself, return a small record with its identifier, original state and `reason: too_large`. Omit the body and leave the journal and route unchanged. Keep subsequent entries accessible and all other harnesses' behavior unchanged.

### 4.6 Installer & upgrade persistence
- **Packaging.** Place the native plugin files `plugin.json`, `mcp_config.json` and `hooks.json` directly under `~/.gemini/config/plugins/crosstalk/`. The isolated listing recognized this layout without an import manifest. Only manage owned files. Refuse conflicts, symlinks and user edits. Leave the shared manifest, settings and other plugins untouched. Verify global operation before release.
- **Upgrades.** Preserve name, permission and refresh choices from the owned installation. Test a fresh `InstallEnv`, conflicting edits, pre-existing permissions and an unchanged second run.
- **Explicit selection.** Require `crosstalk install antigravity` and warn about the account terms, shared configuration and possible quota use before writing. Plain install and unattended `--yes` without a harness name skip new Antigravity setup. A generic reinstall must never remove a registration it would skip restoring. Checks, upgrades and removal must still see existing installations.

---

## 5. Phase 0: Research spikes on `agy 1.6.2` (ordered)

**Privacy & capture rule:** Use synthetic prompts and an isolated workspace / disposable profile. Hook stdin can contain `lastUserInput`, `transcriptPath`, and workspace paths — retain raw captures privately and commit **only** sanitized fixtures with consistent replacement IDs.

**Budget.** The operator authorized use of the installed account as needed. Start with zero-prompt checks, use short synthetic prompts on a low-effort model, record model invocations separately and report quota exhaustion. Stop and amend the plan if a gate fails. Keep the account's sign-in in place and keep the experiments out of the user's global configuration.

**Order.** Start S4, then run a first-turn discovery control before the model-dependent parts of S1 and S3. Complete S2, S5 and S6, and repeat S4 with the chosen packaging. Reserve S7 for the optional continuation follow-up. A result from a temporary probe cannot establish CrossTalk sender behavior.

| Order | Spike | Question | Method | Pass / Decision criteria | Est. prompts |
|---|---|---|---|---|---|
| 1 | **S4** | Process ownership and lifetime | The standalone process closed its tool stream on exit. A fresh client serving the same root created a new process. The shared server outlived a client. | Limit the first build to verified standalone hosts. Exercise `/clear`, `/fork`, sends to closed clients and stale names with the adapter before release. | See spike 26 |
| 2 | **S1** | Packaging, server name and permission isolation | The workspace collision passed. A disposable global profile recognized the plugin with and without an import manifest. | No automatic grants in the revised scope. Test signed-in global calls and cleanup before release. The negative control with a global server remains necessary before any automatic grant. | 2 |
| 3 | **S3** | Identity across delegation | Ask the parent and one child to call the same plugin tool. Compare only allowlisted identity and invocation fields from calls and hooks. | Passed for the first build. See spike 26 for the shared process, distinct current identifiers and counter reset. Nested `Stop` behavior belongs to S7. | 1 |
| 4 | **S2** | Reminder and structured result size | Send a fixed nested system message. Check complete tool steps for a page and a single large body. | Nested message worked. Eager loading still lost the middle of the large result. Use §4.5. Test a disconnect with the real journal in phase 3. | 2 |
| 5 | **S5** | First prompt versus later tool access | Interactive startup missed tools on launch, on manual input and after resume. A later pull worked with [per-tool eager loading](https://antigravity.google/docs/mcp/). | Document retry on a subsequent prompt. A real send and pull must reach the server in live acceptance. No pre-registration or automatic retry. | See spike 26 |
| 6 | **S6** | Hook failure modes | Run six broken hooks in one turn. | All six logged errors and let the turn complete. Test oversized input in the hook unit suite. Continuation fields are outside this build. | 1 |
| Later | **S7** | Continuation cost and reset | For the follow-up only, trigger one `Stop` continuation and compare its counters with the next prompt. | Record invocation count and verify the guard resets. | 1–2 |

---

## 6. Phased implementation plan (after Phase 0 and review approval)

Every slice keeps `go test -race ./...` green, passes `TestSharedCodeImportsNoHarnessPackage`, and carries `Provisional-ADR: 0012`.

### Phase 1 — Minimal core prerequisites
| Slice | Files | Discriminating test (fails before) |
|---|---|---|
| 1a | `internal/adapter/adapter.go`, `internal/msg/notice.go`, `internal/a2a/server.go`, `cmd/crosstalk/install_shims.go` | `TestPeerNoticeNamesHarness` covers `antigravity`; `TestValidateAttestedHarnessAllowList` accepts `antigravity`; `classifyShimParent` matches the S4 parent command. |
| 1b | `internal/harness/harness.go`, `internal/mcpserver/{resolve,server}.go` | Reject nested and ambiguous pulls and replies before `s.agent`. A child calling first creates no journal or descriptor. Concurrent calls sharing an existing agent leave parent notices, routes and delivery state unchanged on refusal. |
| 1c | `internal/shim/agent.go` (and minimal receiver read helper if needed) | Post-`Recover` hook runs before serving traffic and rebuilds marker state from journal without calling `Pull`; retirement cleanup runs while ownership is held. |
| 1d | `internal/receiver/{receiver,mailbox}.go`, `internal/shim/send.go`, `internal/mcpserver` | Test escaped and dense text, notices on both deliveries, a 20,480-byte entry and a maximum-sized message. Only complete returned entries advance. A single oversized entry cannot silently disappear or block access to subsequent entries. |
| 1e | No shared tool annotation | Keep tool declarations unchanged. Verify the plugin config selects eager loading. |

### Phase 2 — Adapter, hook, and installer (`internal/harness/antigravity`)
| Slice | Scope | Discriminating test (fails before) |
|---|---|---|
| 2a | `harness.go` handles binding, discovery, injection and version checks | Verify parent process and identifiers. Reject ambiguous and mismatched paths. An unsupported major fails and a new minor warns. |
| 2b | `hook.go` implements mailbox signals, marker repair and lifecycle callbacks | Test stale process evidence, new registration, pull and arrival ordering, recovery and close. |
| 2c | `hook.go` and `crosstalk hook antigravity pre-invocation` | Test exact reminder output, nested and ambiguous suppression, per-owner debounce, stale markers, malformed input and stalled input within 150 milliseconds. |
| 2d | `install.go`, explicit command selection and check K15 | Test warnings before configuration writes, idempotence, preservation of edits and settings, reinstall, uninstall and upgrade with automatic refresh disabled. Use `CROSSTALK_NAME` for a custom session name. |
| 2e | `cmd/crosstalk/main.go` and automatic follow-up | Exercise `install antigravity`, `uninstall antigravity`, hook dispatch and the fresh upgrade environment. |

### Phase 3 — Harness-name sweep, offline suite, live run, and docs
- **Harness-name sweep.** Update public harness names, the descriptor schema, credential checks, plugin metadata and the messaging skill. Keep the automated compatibility matrix limited to the four existing harnesses. The experimental CLI requires an account and a macOS host.
- **Offline suite.** `TestAntigravityStandalone` uses the local `fakeagy` host to drive the real shim and hook through a clean restart, isolated conversation binding, a verified ask and reply, and refusal of nested calls. The live cases below are tracked in [spike 27](../spikes/27-antigravity-live-run.md#signed-in-global-trial).
- **Live acceptance run (`docs/spikes/27-antigravity-live-run.md`):**
  - L1: Install + `--check` (K15), exact server name verified, negative-control global server still unapproved.
  - L2: Claude/Codex → idle `agy` inform: sender sees `mailboxed`, `agy` stays idle; next prompt pulls body in tool result, no peer text as user input.
  - L3: Mid-turn arrival picked up at next model call without waiting for turn end.
  - L4. An end-of-turn arrival waits for the next prompt. No continuation or automatic announcement is installed.
  - L5–L7: Claude asks `agy`, `agy` asks Codex, `agy` → `agy` round trips (`in_reply_to`, `completed`).
  - L8. After clean quit and crash, send to the closed target and check for stale names or `agent_held` on resume. Record the first manual tool call and verify recovery of an open ask.
  - L9: `/clear` isolation and `/resume` recovery (document gap G1 explicitly if `Supersession` is off).
  - L10: Subagent tool call refused before mailbox/reply access; parent mail and debounce untouched.
  - L11: Large/multi-message backlog drained completely without truncation loss; interrupted pull recovery checked.
  - L12: Binary removal mid-session fails open without breaking turn.
- **Docs & ADR amendments (§7).**

---

## 7. Required ADR and doc edits (when approved / landed)

- **[ADR 0012](../decisions/0012-antigravity-harness-via-hook-mailbox.md)** now records the research proposal in place. Before release, reconcile its provisional choices with measured behavior.
  - Record the measured server name and hook payload.
  - Record how the first build detects supported hosts and bounds output.
  - Keep the cold-resume limit and follow-up experiments explicit.
- The [1.5.0 plan](antigravity-harness.md) is superseded.
- **ADRs 0003, 0006, 0008, `docs/design.md`, `docs/setup.md`, `AGENTS.md`:** Same updates noted in ADR 0012 plus `PluginUpdater`/flag persistence and unbound `list_agents` exposure.

---

## 8. Remaining risks and operator decisions

| # | Risk / Decision | Treatment |
|---|---|---|
| 1 | **Google Terms of Service and installation** | Operator selected explicit installation on 2026-12-22. Warn before changing configuration. |
| 2 | **Nested identity and tool discovery** | S3 established distinct child metadata. Test enforcement before registration. A first prompt can miss a tool even after resume. A second prompt worked in S5. |
| 3 | **Closed conversation with live shim** (opt-in `sharedServer` `"attach"`/`"auto-start"`) | Tested directly in S4; document honestly if a shim outlives a closed terminal. |
| 4 | **Cold resume** | Document and verify the manual first call in L8. |
| 5 | **Unbound `list_agents` exposure** | App 2.0 / IDE sharing `~/.gemini/config/` can list local/paired agents even though they stay `unbound` for messaging. Documented. |
| 6 | **Continuation spend** | Defer the feature and S7. The first build installs no continuation hook. |
| 7 | **Refresh (ADR 0030) continuity** | `execve` preserves PID (and normally `started_at`); verify marker survives refresh and reconciles from journal on bind. |

---

## 9. Separate from this plan: Issue #382

Both reviewers independently reproduced the journal retention defect in `internal/journal/journal.go:186-199,242-267` (filed as **issue #382**):
- After 25 simulated hours (>24 h retention window), an unanswered outbound ask recorded as `submitted` then `mailboxed` vanished, losing data needed for deadline restoration and receipt validation.
- An accepted outbound ask survived an expiry notice in `mailboxed`, `delivered`, and `confirmed`; the `mailboxed` and `delivered` notices survived, while the `confirmed` notice was pruned, leaving the ask eligible for a duplicate expiry.
- Current live path: a paired-host/remote ask to OpenCode or Pi (`internal/shim/remote_send.go:159-204`, `internal/harness/pi/inject.go:38-48`, `internal/harness/opencode/inject.go:13-25`). The Codex queue rejects incoming asks (`internal/harness/codex/route.go:63-65`).

**Fix #382 as its own standalone PR** with sender-side tests covering timer restoration and no duplicate expiry, independent of Antigravity.

## 10. Review disposition

Claude reviewed the revised design and first measurements on 2026-12-22. The operator approved the following scope conditional on passing the remaining research gates.

1. **Output size — accepted.** Remove the forced first entry. Verify complete delivery of one large body as well as a page. A file reference alone fails the test.
2. **Nested calls — accepted.** Place the check before registration. Test that a first call from a child leaves no descriptor or journal.
3. **Continuation eligibility — accepted for a follow-up.** Defer automatic announcements and continuations. A pending bit alone cannot identify the message that could justify a continuation.
4. **Explicit setup — accepted for the proposal.** Require explicit setup and test both unattended installation and preservation of previous choices during reinstall.
5. **Shared server — accepted.** Exclude ambiguous hosts until the adapter can prove their lifetime. A shared tool process survived terminal closure in spike 26.
6. **Discovery — accepted with a modified control.** The manual control showed that the client waited for input to start the tool process. The later prompt worked. See spike 26.

### Focused review after the size and startup experiments

Claude reviewed the revised size guard against `Receiver.pull`, `Shim.Mailbox` and `boundTool`. Accept sizing before journal changes, preserving unrelated notices for a later call, refusing oversize arrivals and returning a small unmarked record for old or outbound entries. The shim currently adds notices after the receiver has marked the page. Checking the final result there alone would be too late. Pin exact limits, escaped text, dense text, partial pages, outbound entries and held notices with tests. Accept deferring all grants. Keep existing on-call binding because a second binding gate cannot make the client publish tools earlier.

**Rollout.** Validate in an isolated installation before enabling any user installation. Leave other harness registrations unchanged. If the trial fails, stop the experiment, uninstall only owned entries from the test profile and verify the remaining configuration against the pre-install snapshot. Preserve the journal. Do not advertise support until the live gates pass.
