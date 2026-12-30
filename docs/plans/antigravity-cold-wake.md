# Change Plan — Antigravity Cold Idle Wake (`crosstalk wait` + `--cold-wake`)

- **Status.** Operator-approved 2026-12-30 (keeping local-peers-only wake with documented mid-turn remote-`Stop` trade-off while parked); merged in PR #404 and shipped in `v0.4.1` (verified live on Homebrew `v0.4.1`: `PreInvocation` auto-armed `crosstalk wait` inside Standard Sandbox Mode with zero prompts, stayed parked cleanly for 29m29s and ~70m without timing out, and woke cold on a Codex peer message with zero keystrokes; parked waiter keeps the session marked active / `fullyIdle: false`).
- **Date:** 2026-12-30
- **Repo baseline:** `origin/main` at `d7e50b7` (post Antigravity Phases 1–4: PRs #398, #399, #401, #402)
- **Measured CLI:** `agy 1.6.6` (macOS, Homebrew cask)
- **Prior documents:**
  - [ADR 0012 — Antigravity harness via hook mailbox](../decisions/0012-antigravity-harness-via-hook-mailbox.md)
  - [Antigravity Harness Enhancements Plan](antigravity-enhancements.md)
  - [ADR 0028 — Codex `--no-daemon` queue wake](../decisions/0028-codex-no-daemon-queue-wake.md)

---

## 1. Problem & Operator Decisions

With Phases 1–4 merged, an active Antigravity CLI (`agy`) session receives mail at its next `PreInvocation` or via a single end-of-turn `Stop` continuation (`fullyIdle: true`). However, an **already-idle** `agy` session still cannot wake until the user types a new prompt. Google's documented Sidecars API (`agentapi send-message`) is Desktop App only and explicitly unsupported in `agy` CLI and `agy --hub`.

Live measurements on `agy 1.6.6` (Section 2) proved a documented, zero-keystroke, fully sandboxed wake path for `agy` CLI: a silent, non-daemon background `run_command` (`WaitMsBeforeAsync: 500`, `IsDaemon: false`, `BypassSandbox: false`) whose completion notification wakes the idle session as a `SYSTEM_MESSAGE` in ~100 ms with zero tokens burned while idle.

Recorded from the operator interview on 2026-12-30:

1. **Opt-in install flag (`--cold-wake`):** Auto-arming hooks are **off by default** and enabled only when the operator passes `--cold-wake` to `crosstalk install antigravity` (or `crosstalk reinstall antigravity --cold-wake`). Automatic upgrades (`PluginStep`) preserve `--cold-wake`; plain `crosstalk reinstall antigravity` resets it to off (matching `--no-stop-delivery`). The shim still maintains the tiny wake sequence file for every bound Antigravity session so users or models can also run `crosstalk wait` manually without reinstalling.
2. **Triggering & `/resume`:** When `--cold-wake` is enabled, `SessionStart` injects the startup instruction on Turn 1 of a new session, `crosstalk wait`'s wake output instructs the model to re-arm after handling mail, and a liveness-gated, debounced `PreInvocation` (`invocationNum == 0`) fallback (`wake-check`) handles `--conversation` / `/resume` and missed re-arms without nagging when the user is in `plan` mode or declines.
3. **Wake eligibility:** **Verified local peers only** — immediate (`msg.Immediate`), verified, local registered peer sessions (`stopEligible(m, d) && !d.SenderRemote`). Explicitly excludes paired-host remote peers, role-inbox traffic (`Inbox != ""` / `InboxCopy`), recovered mailbox entries (`OpenMailbox`), pre-dispatch replayed tasks (`Replayed: true`), internal CrossTalk notices (`PrincipalCrossTalk`), local CLI sends (`crosstalk send`), `next_turn` mail, and unverified senders. This mirrors ADR 0028's conservative quota boundary.
4. **CLI surface:** Top-level **`crosstalk wait`** (zero arguments; refuses non-Antigravity environments and nested subagents).

### Trade-off requiring explicit operator sign-off (surfaced by Codex review)

- **Remote end-of-turn `Stop` delivery while `crosstalk wait` is parked:** Because `crosstalk wait` runs as a background `run_command`, Antigravity reports `fullyIdle: false` on `Stop` while it is parked — and Antigravity's `Stop` payload exposes only the boolean `fullyIdle`, not a list of active background tasks, so CrossTalk cannot safely relax `fullyIdle` without firing `Stop` during unrelated subagents or long commands. Consequently, **while `crosstalk wait` is actively parked**, verified paired-host **remote** peer messages arriving mid-turn will wait for the next `PreInvocation` / user prompt instead of triggering a Phase 1 `Stop` continuation (whereas when `--cold-wake` is off or no waiter is parked, Phase 1 `Stop` continues to drain remote messages at turn end). This trade-off is documented explicitly in ADR 0012 and the `--cold-wake` warning text; operator sign-off on this plan confirms acceptance (or switches cold wake eligibility to include paired-host remote peers).

---

## 2. Live Measurements on `agy 1.6.6` (2026-12-30)

All probes ran in isolated temporary Git repositories with scrubbed `ANTIGRAVITY_*` / `AGY_*` parent environments and `--effort low`, leaving `~/.gemini/config/` untouched.

| Probe | Method | Measured result |
|---|---|---|
| Background-task cold idle wake (PTY) | Launched interactive `agy`, backgrounded a silent waiter via `run_command` (`WaitMsBeforeAsync: 500`, `IsDaemon: false`), ran an unrelated user prompt while parked, waited 3 s of silence, then signaled the waiter with zero keystrokes. | Waiter printed a fixed notice and exited `0` → Antigravity woke the idle session in **93 ms** (`source: "SYSTEM"`, `type: "SYSTEM_MESSAGE"`, never `USER_INPUT`), reused prompt cache (`~13.3k` cached / `~2.4k` fresh tokens), burned 0 tokens while idle. Normal user prompts while parked worked immediately without disturbing the waiter. |
| `SessionStart` + unrelated Turn 1 prompt | Configured `SessionStart` hook returning `{"injectSteps":[{"systemMessage":{"systemMessage":"..."}}]}` and launched interactive `agy` with `"What is 2+2? Reply with just the number."`. | `SessionStart` fired ~22 ms before Turn 1 `PreInvocation(0)` with keys `artifactDirectoryPath`, `conversationId`, `cwd`, `hookEventName`, `lastUserInput`, `modelName`, `rootConversationId`, `transcriptPath`, `workspacePaths`. Model immediately started the background waiter AND answered `4`. |
| Approval prompts in plain default `agy` and `agy --sandbox` | Ran without `--dangerously-skip-permissions` and without editing `settings.json` permissions. | **Zero approval prompts** in both plain default `agy` and `agy --sandbox`: `run_command` with `BypassSandbox: false` auto-runs in default Auto mode. |
| Standard Sandbox Mode (`BypassSandbox: false`) scratch access & binary exec | Waiter ran with `BypassSandbox: false` and read/wrote `<appDataDir>/brain/<root_id>/scratch/.crosstalk-wake` and `.crosstalk-wait.pid`; also verified executing binaries in `/opt/homebrew/bin` and `~/.local/bin` inside sandbox. | All succeeded with zero sandbox errors (`ANTIGRAVITY_CONVERSATION_ID`, `ANTIGRAVITY_ROOT_CONVERSATION_ID`, and `ANTIGRAVITY_APP_DATA_DIR` are present in `run_command`). Standard Sandbox Mode blocks `AF_UNIX` connect and `~/.local/state/crosstalk/`. |
| Consecutive cold wakes + automatic re-arm | Signaled `seq=1` after 3 s idle, waited for reply + re-arm, then signaled `seq=2` after another 3 s idle. | Cold Wake 1: **118 ms**, model replied and re-armed with `baseline=1`. Cold Wake 2: **124 ms**, model replied and re-armed with `baseline=2`. `Stop` saw `fullyIdle: false` whenever the waiter was active and stood down automatically. |
| `--conversation` resume | Resumed the same conversation ID with `agy --conversation <id> -p ...`. | **`SessionStart` did NOT fire on resume** (`fired_on_resume=false`), confirming the need for the liveness-gated `PreInvocation(0)` fallback. |

---

## 3. Canonical Pipelines & Invariants

- **Single receiver chain untouched:** All inbound messages still flow through `authenticate → dedupe → hop-chain → policy → Inject`, with `MailSignal` and `MailPulled` invoked under the receiver's pull lock. Zero changes to `internal/adapter`, `internal/receiver`, `internal/shim`, `internal/mcpserver`, `internal/a2a`, or `internal/wire`.
- **No harness branching in shared packages:** `TestSharedCodeImportsNoHarnessPackage` remains green; all Antigravity wake logic lives in `internal/harness/antigravity`, with thin CLI dispatch in `cmd/crosstalk/main.go` and `cmd/crosstalk/install.go`.
- **No peer text outside `receive_message`:** The wake file `<artifacts_dir>/scratch/.crosstalk-wake` holds only `{"owner":"<uuidv7>","wake_seq":N,"ack_seq":M}` — zero sender names, message IDs, bodies, or counts. `crosstalk wait` and the `--cold-wake` hooks emit only fixed literal notices naming `receive_message` on `crosstalk_crosstalk`.
- **Permissions left untouched:** ADR 0012's rule never to edit Antigravity `settings.json` permissions stays intact.
- **Fail open within 150 ms:** `SessionStartHook` and `WakeCheckHook` enforce the 64 KiB stdin cap and 150 ms deadline, never open the journal, and print `{}` with exit `0` on any error, malformed input, or nested call.
- **Trust boundary for sandbox-writable scratch files:** Inside Standard Sandbox Mode (`BypassSandbox: false`), `crosstalk wait` cannot dial `AF_UNIX` sockets or read `~/.local/state/crosstalk/`. Because any other sandboxed `run_command` in the same session can already exit `0` to wake Antigravity directly, and ADR 0012 Decision 4 treats the local account as trusted, `<artifacts_dir>/scratch/.crosstalk-wake` is a local trusted-account signal (never a peer trust boundary). `crosstalk wait` validates strict UUIDv7 `owner`, bounded regular files, and fd-anchored paths so malformed/special files cannot crash, hang, or redirect it.

---

## 4. Detailed Design

### 4.1 Directory-descriptor-anchored scratch I/O (`internal/harness/antigravity/scratchfs.go`)

All scratch directory operations (in the shim, `crosstalk wait`, and hooks) anchor to a verified directory file descriptor using `golang.org/x/sys/unix` (`Openat`, `Fstat`, `Fstatat`, `Renameat`, `Unlinkat`, `Flock`), eliminating path-resolution TOCTOU windows, symlink traversal, and FIFO/special-file hangs:

1. **`openScratchDir(artifactsDir string) (int, error)`:**
   - Opens `artifactsDir` with `O_RDONLY|O_DIRECTORY|O_NOFOLLOW|O_CLOEXEC`; `Fstat` verifies `S_IFDIR` and `Uid == os.Geteuid()`.
   - Ensures `"scratch"` exists via `Mkdirat(artFD, "scratch", 0700)` (ignoring `EEXIST`).
   - Opens `"scratch"` via `Openat(artFD, "scratch", O_RDONLY|O_DIRECTORY|O_NOFOLLOW|O_CLOEXEC)`; `Fstat` verifies `S_IFDIR` and `Uid == os.Geteuid()`.
   - Closes `artFD` and returns `scratchFD`.
2. **`readRegularFileAt(dirFD int, name string, maxBytes int64) ([]byte, error)`:**
   - `Openat(dirFD, name, O_RDONLY|O_NOFOLLOW|O_NONBLOCK|O_CLOEXEC, 0)` (never follows symlinks, never blocks on a FIFO).
   - `Fstat` verifies `S_IFREG` (rejects FIFOs, sockets, devices, directories).
   - Reads at most `maxBytes+1` (4 KiB cap for all scratch JSON files); returns error if oversized.
3. **`statRegularFileAt(dirFD int, name string)`:**
   - `Fstatat(dirFD, name, &st, AT_SYMLINK_NOFOLLOW)`; verifies `S_IFREG` and returns `(ModTime, Size, Ino)`.
4. **`writeFileAtomicAt(dirFD int, name string, data []byte) error`:**
   - Checks `Fstatat(dirFD, name, &st, AT_SYMLINK_NOFOLLOW)`: if the target exists and is not `S_IFREG` (e.g., symlink, directory, FIFO), refuses.
   - Creates a random-suffixed temp file via `Openat(dirFD, tmpName, O_WRONLY|O_CREAT|O_EXCL|O_NOFOLLOW|O_CLOEXEC, 0600)`, writes all bytes, closes, and atomically replaces via `Renameat(dirFD, tmpName, dirFD, name)` (unlinking `tmpName` via `Unlinkat` on any error).
5. **`openLockFileAt(dirFD int, name string) (int, error)`:**
   - `Openat(dirFD, name, O_RDWR|O_CREAT|O_NOFOLLOW|O_NONBLOCK|O_CLOEXEC, 0600)`, `Fstat` verifies `S_IFREG`, then non-blocking `Flock(fd, LOCK_EX|LOCK_NB)`.

### 4.2 Wake signal file & retry recovery in the shim (`internal/harness/antigravity/wake.go`, `harness.go`, `hook.go`)

1. **Top-level-only `<artifacts_dir>` recording:**
   - In `Harness.Identify`, store `h.artifacts[root] = path` **only when `root == current`** (never on nested subagent calls such as nested `list_agents`, whose `artifacts_dir` points to the child conversation). Delete `h.artifacts[b.SessionRef]` in `CloseMailbox`.
2. **Wake eligibility:**
   - `wakeEligible(m msg.Message, d adapter.Delivery) bool` = `stopEligible(m, d) && !d.SenderRemote`.
   - Track in-memory per-session `wakeSeq uint64`, `wakeAckSeq uint64`, `wakeIDs map[string]struct{}`, `wakeRetry *time.Timer`, and `wakeBackoff time.Duration` on `marker` (never populated from recovered mail at `OpenMailbox`).
3. **Wake file contract (`<artifacts_dir>/scratch/.crosstalk-wake`):**
   - Schema: `{"owner":"<uuidv7>","wake_seq":<uint64>,"ack_seq":<uint64>}` (`0600`, written via `openScratchDir` + `writeFileAtomicAt`).
   - `OpenMailbox(b, pending)`: if `h.artifacts[b.SessionRef]` is known, publish `{owner: m.Owner, wake_seq: 0, ack_seq: 0}` so any running waiter resets cleanly to the new registration owner without firing on recovered mail.
   - `MailSignal(ctx, m, d)`: when `wakeEligible(m, d)` is true, increment `mk.wakeSeq`, add `m.MessageID` to `mk.wakeIDs`, and publish the latest snapshot.
   - `MailPulled(ctx, b, more, mailboxed)`: intersect `mk.wakeIDs` with remaining `mailboxed()` IDs; when `len(mk.wakeIDs) == 0 && mk.wakeAckSeq < mk.wakeSeq`, advance `mk.wakeAckSeq = mk.wakeSeq` and publish.
4. **Bounded-backoff retry on transient publish failure:**
   - Mirroring `publish()` in `hook.go`, `publishWake(ref string, m *marker)` retries failed writes of the latest authoritative `(m.Owner, m.wakeSeq, m.wakeAckSeq)` snapshot under `h.mu` with bounded exponential backoff (`250 ms` → `500 ms` → `1 s` → `2 s` → cap `5 s`), checking `h.mail[ref] == m` before each attempt and resetting backoff on success or state change. `CloseMailbox` cancels `m.wakeRetry` before deleting `h.mail[ref]`.
   - Publish failures still log a warning and never fail `OpenMailbox`, `MailSignal`, or `MailPulled`, while the retry timer ensures a single transient I/O error never loses the sole wake or leaves a stale owner/ack document permanently.

### 4.3 Serializing `Stop` and `crosstalk wait` claims (`internal/harness/antigravity/claims.go`, `hook.go`)

To guarantee **at most one continuation/wake per local arrival** across all orderings:

1. **`Stop` claims before `crosstalk wait` starts:**
   - When `claimStop` grants `Continue: true` under `h.mu`, it advances `mk.claimedContinueSeq = mk.continueSeq` **and** advances `mk.wakeAckSeq = mk.wakeSeq` and calls `h.publishWake(e.ConversationID, mk)`. If `crosstalk wait` starts afterward, it sees `wake_seq <= ack_seq` and does not re-trigger for the already-`Stop`-claimed arrival.
2. **`crosstalk wait` wakes during an active turn before `Stop` runs (`fullyIdle: true`):**
   - `StopHook` reads `<artifacts_dir>/scratch/.crosstalk-wait-state` via `openScratchDir` + `readRegularFileAt` (best-effort, capped at 4 KiB) and includes optional `WaiterOwner` and `WaiterLastWoken` fields in the `stopEvent` sent over the mutually-verified sibling socket.
   - Under `h.mu`, `claimStop` checks whether `e.WaiterOwner == mk.Owner && e.WaiterLastWoken >= mk.wakeSeq` and every currently unpulled ID in `mk.eligible` belongs to `mk.wakeIDs` (i.e., no unclaimed `Stop`-only remote message is waiting). If so, `claimStop` advances `mk.claimedContinueSeq = mk.continueSeq` and returns `Continue: false`, preventing a second continuation on the same local arrival. (If an unclaimed remote message is also in `mk.eligible`, `Stop` still claims once for the remote message.)

### 4.4 Top-level `crosstalk wait` (`cmd/crosstalk/main.go`, `internal/harness/antigravity/wait.go`)

1. **CLI contract:**
   - `crosstalk wait` accepts no positional arguments or flags other than `-h`/`--help` (usage, exit `0`; unknown args exit `2`).
   - Reads `ANTIGRAVITY_CONVERSATION_ID`, `ANTIGRAVITY_ROOT_CONVERSATION_ID`, `ANTIGRAVITY_APP_DATA_DIR`.
   - Missing or malformed env vars → concise message on stderr, exit `2`.
   - Nested subagent (`convID != rootID`) → prints `"CrossTalk: crosstalk wait only runs in root conversations, not subagents.\n"` on stdout and exits `0` synchronously.
   - Validates `validID(convID)`, `validID(rootID)`, and `filepath.IsAbs(appData) && filepath.Clean(appData) == appData`, then opens `scratchFD` via `openScratchDir(filepath.Join(appData, "brain", rootID))`.
2. **Single-waiter guarantee (`flock`):**
   - Opens `.crosstalk-wait.lock` via `openLockFileAt(scratchFD, ".crosstalk-wait.lock")`.
   - On `EWOULDBLOCK` / `EAGAIN`: prints `"CrossTalk: background waiter is already running for this conversation.\n"` on stdout and exits `0` synchronously.
   - Once locked, atomically writes a fresh UUIDv7 `run_id` to `.crosstalk-wait-run` via `writeFileAtomicAt`.
3. **Race-free, spin-free wake sequence check (`.crosstalk-wait-state`):**
   - `waitState` stores `{"owner":"<uuidv7>","last_woken":<uint64>}` (`0600`, atomic rename in `scratchFD`).
   - For a read `wakeDoc{Owner, WakeSeq, AckSeq}` (requiring `msg.IsUUIDv7(wakeDoc.Owner)`):
     - If `wakeDoc.WakeSeq == 0`: not woken.
     - `baseline := wakeDoc.AckSeq`; if `state.Owner == wakeDoc.Owner && state.LastWoken > baseline`, `baseline = state.LastWoken`.
     - Wake iff `wakeDoc.WakeSeq > baseline`.
   - On wake: writes `.crosstalk-wait-state` `{Owner: wakeDoc.Owner, LastWoken: wakeDoc.WakeSeq}` atomically, prints the fixed literal wake notice (with `waitCommand()` re-arm instruction) to stdout, and exits `0`.
4. **Watch loop, orphan protection, and clean shutdown:**
   - Registers `signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)`.
   - Records `startPPID := os.Getppid()`.
   - Polls `statRegularFileAt(scratchFD, ".crosstalk-wake")` every `200 ms`, reading via `readRegularFileAt` only when `(ModTime, Size, Ino)` changes (handles atomic `Renameat` identically on macOS and Linux).
   - On `SIGINT` / `SIGTERM` or parent death (`startPPID > 1 && os.Getppid() != startPPID`): exits `0` with **no stdout** and releases `flock`.
5. **`waitCommand()` resolution:**
   - If `exec.LookPath("crosstalk")` resolves (after `filepath.EvalSymlinks`) to the same file as `os.Executable()`, emit `crosstalk wait`; otherwise emit single-quoted absolute executable path + ` wait`.

### 4.5 Opt-in `--cold-wake` hooks (`internal/harness/antigravity/hook.go`, `wait.go`, `cmd/crosstalk/main.go`)

1. **Hook commands:**
   - `crosstalk hook antigravity session-start` → `antigravity.SessionStartHook(stdin, stdout)`
   - `crosstalk hook antigravity wake-check` → `antigravity.WakeCheckHook(stdin, stdout)`
2. **Event validation:**
   - `SessionStart`: requires `HookEventName == "SessionStart"`, `ConversationID == RootConversationID`, `valid(RootConversationID, ConversationID, ArtifactDirectoryPath)`.
   - `PreInvocation` (`wake-check`): requires `HookEventName == "PreInvocation"`, `InvocationNum != nil && *InvocationNum == 0`, `ConversationID == RootConversationID`, `valid(RootConversationID, ConversationID, ArtifactDirectoryPath)`.
3. **Liveness + no-nag debounce (`.crosstalk-wait-nudge` in `scratchFD`):**
   - Stores `{"host_pid":<int>,"host_start":"<rfc3339nano>","run_id":"<uuidv7>"}` using `ownerproof.Info(os.Getppid())` and `.crosstalk-wait-run`.
   - Both hooks probe `.crosstalk-wait.lock` via `openLockFileAt` (immediately closing if acquired): if `EWOULDBLOCK`, a live waiter is already running → print `{}` and exit `0`.
   - `SessionStartHook`: writes `.crosstalk-wait-nudge` with current `(host_pid, host_start, run_id)` and emits the `injectSteps` `systemMessage`.
   - `WakeCheckHook`: compares current `(host_pid, host_start, run_id)` against `.crosstalk-wait-nudge`. If identical → `{}`. If missing or changed (resumed conversation in a new `agy` host, OR a previous waiter ran with a new `run_id` and later exited/`SIGKILL`d without re-arming) → updates `.crosstalk-wait-nudge` and emits the `injectSteps` `systemMessage` once.
   - **Shared `agy server` scope note:** Under `agy server`, closing a tab leaves the daemon (`host_pid`, `host_start`) alive. If a waiter *did* run before the tab closed, its `run_id` changed, so resuming that conversation re-arms once cleanly. If the user **declined** the waiter (so no waiter ever started and `run_id` never changed), suppression lasts for the lifetime of that daemon; users can re-enable anytime by running `crosstalk wait` manually or restarting `agy server`.

### 4.6 Install flag, plugin layout, downgrade path, and docs (`cmd/crosstalk/install.go`, `internal/harness/antigravity/install.go`)

1. **CLI flag (`cmd/crosstalk/install.go`):**
   - Add `--cold-wake` to `install` and `reinstall` (reject with `--check`; require `antigravity` in `o.names`; merge cleanly into `env.Experimental[antigravity.ColdWakeOption] = true` alongside `--no-stop-delivery` and `--codex-no-daemon-queue`).
2. **Plugin layouts (`internal/harness/antigravity/install.go`):**
   - Add `ColdWake bool` to `installation` (valid only when `!Layout.legacy()`).
   - Default (`ColdWake == false`): `hooks.json` is **byte-for-byte identical** to current `origin/main` (zero churn and zero downgrade friction for default installs).
   - Opt-in (`ColdWake == true`): adds top-level `"crosstalk-cold-wake"` hook block in `hooks.json` (`SessionStart` → `hook antigravity session-start`, `PreInvocation` → `hook antigravity wake-check`, timeout `2`).
   - `inspectForWrite` matches all valid `(Layout, ColdWake)` combinations (`layoutCurrent`/`layoutNoStop` × `{false, true}`, plus `layoutLegacyV1`/`layoutLegacyV0` × `{false}`).
   - Automatic upgrade (`PluginStep`) preserves `old.ColdWake`; explicit `reinstall` resets `ColdWake` to `false` unless `--cold-wake` is passed.
   - Update `InstallWarning()` and K15 check text to note `--cold-wake` quota impact (each cold wake is a paid turn) and the mid-turn remote-`Stop` trade-off while `crosstalk wait` is parked.
3. **Downgrade procedure (documented in `docs/setup.md` and tested):**
   - Before downgrading a `--cold-wake` install to an older CrossTalk binary that does not recognize `"crosstalk-cold-wake"`, run `crosstalk reinstall antigravity` (adding `--no-stop-delivery` if Stop opt-out is desired) using the cold-wake-capable binary to restore the standard pre-cold-wake layout.
   - If the binary was already replaced with an older version, remove `~/.gemini/config/plugins/crosstalk/` and re-run `crosstalk install antigravity` (plus `--no-stop-delivery` if desired).
4. **Docs & ADR:**
   - Update `docs/decisions/0012-antigravity-harness-via-hook-mailbox.md` in place (Provisional ADR 0012).
   - Update `docs/setup.md`, `docs/design.md`, and `plugins/crosstalk/skills/crosstalk/SKILL.md` (keeping all `cmd/crosstalk/docs_test.go` and `cmd/crosstalk/site_test.go` checks green).

---

## 5. Failure Modes & Edge Cases

| Scenario | Behavior |
|---|---|
| Nested subagent calls `list_agents` after parent registers | `h.Identify` ignores `artifacts_dir` when `root != current`; parent wake file path stays intact. |
| Remote peer arrives while `crosstalk wait` is parked | `wakeEligible` is `false` and `Stop` sees `fullyIdle: false`; remote message stays `mailboxed` until next `PreInvocation` / user prompt (explicitly documented trade-off). |
| Remote peer arrives when no waiter is parked | Phase 1 `Stop` hook claims once and drains at end of turn as before. |
| Local peer arrives, waiter wakes during active turn before pull, then `Stop` runs | `StopHook` forwards `WaiterOwner`/`WaiterLastWoken`; `claimStop` suppresses duplicate `Stop` continuation. |
| Local peer arrives, `Stop` claims first, then `crosstalk wait` starts | `claimStop` advances `wakeAckSeq = wakeSeq` and publishes `.crosstalk-wake`; waiter does not re-wake. |
| Transient I/O failure writing `.crosstalk-wake` | `publishWake` retries the latest authoritative snapshot with bounded exponential backoff under `h.mu` until success or `CloseMailbox`. |
| Recovered mail (`OpenMailbox`) or `Replayed: true` task | Not wake-eligible; `.crosstalk-wake` resets to `wake_seq: 0` for the new owner; no wake storm after restart. |
| Nested subagent runs `crosstalk wait` or fires `SessionStart` / `PreInvocation` | `convID != rootID` rejected immediately in both `crosstalk wait` (synchronous exit `0`) and hooks (`{}`). |
| Model runs `crosstalk wait` twice | Second invocation fails non-blocking `flock` on `.crosstalk-wait.lock` and exits `0` synchronously. |
| Model wakes, forgets `receive_message`, and re-arms `crosstalk wait` | `last_woken == wake_seq` in `.crosstalk-wait-state` suppresses re-triggering; zero spin loop. |
| New local peer message arrives in gap between `receive_message` and re-arm | `wake_seq > max(ack_seq, last_woken)` wakes immediately on startup; zero lost wakes. |
| User declines / `plan` mode | `.crosstalk-wait-nudge` suppresses repeat nudges for `(host, run_id)` (for standalone session or `agy server` daemon lifetime; manual `crosstalk wait` always works). |
| Symlink, directory swap, or FIFO planted at `<artifacts_dir>`, `scratch/`, or any scratch file | `Openat` / `O_NOFOLLOW` / `O_NONBLOCK` / `Fstat(S_IFREG)` / `Renameat` / `Uid == os.Geteuid()` rejects traversal, refuses swaps, and never blocks on FIFOs. |
| `agy` exits or kills background tasks | `SIGINT`/`SIGTERM` or `ppid` change causes `crosstalk wait` to exit `0` silently (no stdout) and release `flock`. |
| Downgrade from `--cold-wake` to older binary | Run `crosstalk reinstall antigravity [--no-stop-delivery]` before replacing binary (or remove plugin dir and reinstall with older binary). |

---

## 6. Discriminating Tests & Verification Bar

1. **Top-level wake routing, eligibility & retry (`internal/harness/antigravity/wake_test.go`):**
   - Parent registration → nested `list_agents` with child `artifacts_dir` → eligible local arrival → wake file written only to parent's `scratch/.crosstalk-wake`.
   - `MailSignal` increments `wake_seq` ONLY for direct, immediate, verified local peers; remote peers, role-inbox, recovered mail, `Replayed: true`, `crosstalk send`, `next_turn`, and unverified senders do not.
   - `MailPulled` advances `ack_seq = wake_seq` only once all wake-eligible IDs are drained.
   - `.crosstalk-wake` contains zero peer text, sender names, or message IDs.
   - Injected publish failures on initial `OpenMailbox`, `MailSignal`, `MailPulled`, and owner replacement recover automatically via retry without another message, and cancel cleanly on `CloseMailbox`.
2. **`Stop` ↔ waiter serialization (`internal/harness/antigravity/wake_test.go`):**
   - Order A: `Stop` claims local arrival → `crosstalk wait` starts afterward → does NOT wake.
   - Order B: `crosstalk wait` wakes local arrival before pull → `StopHook` fires with `fullyIdle: true` → suppressed (`{}`), while an unclaimed remote arrival in the same mailbox still triggers `Stop` once.
   - Concurrent pull during wake/stop yields at most one continuation.
3. **fd-anchored scratchfs safety (`internal/harness/antigravity/scratchfs_test.go`):**
   - Symlink at `<artifacts_dir>`, `scratch/`, `.crosstalk-wake`, `.crosstalk-wait.lock`, `.crosstalk-wait-state`, `.crosstalk-wait-run`, `.crosstalk-wait-nudge` rejected.
   - Named pipe (`mkfifo`) at any scratch file rejected immediately without blocking.
   - Oversized file (`> 4 KiB`) rejected cleanly.
4. **`crosstalk wait` & hooks (`internal/harness/antigravity/wait_test.go`):**
   - Cold wake on `0 → 1`, gap-race immediate wake (`wake_seq=2, ack_seq=1, last_woken=1`), no-spin (`wake_seq=1, ack_seq=0, last_woken=1`), single-waiter `flock`, nested subagent rejection, missing/malformed env exit `2`, `SIGTERM`/cancel silent exit `0`.
   - `SessionStartHook` and `WakeCheckHook`: Turn 1 no-duplicate, decline stays silent across Turn 2+ and same-daemon resume, standalone host change re-arms once, armed-then-killed `run_id` change re-arms once under same daemon, `invocationNum > 0` silent, live lock silent.
5. **Install, upgrade & downgrade (`internal/harness/antigravity/install_test.go`, `cmd/crosstalk/install_antigravity_test.go`):**
   - Default install omits `"crosstalk-cold-wake"` (byte-for-byte identical to baseline).
   - `--cold-wake` writes `"crosstalk-cold-wake"`, rejects `--check`, requires naming `antigravity`, composes with `--no-stop-delivery` and `--codex-no-daemon-queue`, preserves across `PluginStep`, resets on plain `reinstall`, and preserves `--no-stop-delivery` during rollback `reinstall antigravity --no-stop-delivery`.
   - `settings.json` permissions remain byte-for-byte untouched.
6. **Live `agy 1.6.6` validation before PR merge:**
   - `agy plugin validate --strict --json` on both `--cold-wake` layouts (with and without `--no-stop-delivery`).
   - Full `go test -race ./...` and `go vet ./...` green.

---

## 7. Review Disposition (Codex Adversarial Review, 2026-12-30)

Single-pass review run via `codex-companion.mjs adversarial-review` against `origin/main` (`d7e50b7`).

| # | Severity | Finding | Disposition |
|---|---|---|---|
| 1 | High | Nested `list_agents` call in `Identify` would overwrite parent's `h.artifacts[root]` with child's artifact dir. | **Adopted (§4.2, §6).** Guard `if root == current { h.artifacts[root] = path }` and add dedicated nested-`list_agents` regression test. |
| 2 | High | Sandbox-writable scratch files allow another sandboxed command to manufacture/suppress wakes without live shim verification. | **Partially adopted / boundary documented (§3, §4.4, ADR 0012).** Standard Sandbox Mode blocks `AF_UNIX` connect and `~/.local/state/crosstalk/`, and requiring `BypassSandbox: true` would break zero-prompt default `agy`. Moreover, any sandboxed `run_command` can already wake Antigravity directly by exiting `0`, and ADR 0012 Decision 4 scopes the local account as trusted. Adopted strict UUIDv7 owner checks, bounded regular-file reads, and `Stop`↔waiter serialization; documented the trusted-account boundary explicitly in §3 and ADR 0012. |
| 3 | High | Pathname `Lstat` + pathname create/rename has TOCTOU; `os.Stat`/reads follow symlinks and can block on FIFOs. | **Adopted (§4.1, §6).** Replaced all pathname checks with directory-fd-anchored `unix.Openat` / `O_NOFOLLOW` / `O_NONBLOCK` / `Fstat(S_IFREG)` / `Renameat` / `Unlinkat` helpers (`scratchfs.go`) and added symlink, swap, FIFO, and oversized-file tests. |
| 4 | High | Transient publish failure on `.crosstalk-wake` could lose the sole wake or leave stale owner/ack state indefinitely. | **Adopted (§4.2, §6).** Added bounded-backoff retry timer (`wakeRetry`) on `marker` publishing the latest authoritative snapshot with ownership check and `CloseMailbox` cancellation, plus fault-injection tests. |
| 5 | High | Parked waiter makes `fullyIdle: false`, suppressing existing Phase 1 `Stop` continuations for verified paired-host remote mail arriving mid-turn. | **Adopted (§1, §4.6, §5, ADR 0012).** Because `Stop` exposes only boolean `fullyIdle` (not background task list), relaxing `fullyIdle` would misfire during unrelated background work. Kept `fullyIdle: true`, corrected the failure-mode table, added explicit operator sign-off callout in §1, and documented the trade-off in ADR 0012 and the `--cold-wake` install warning. |
| 6 | High | `Stop` and `crosstalk wait` could independently claim the same local arrival (in either order). | **Adopted (§4.3, §6).** Serialized both paths: `claimStop` advances `wakeAckSeq = wakeSeq` and publishes `.crosstalk-wake`; `StopHook` passes `WaiterOwner`/`WaiterLastWoken` over the verified sibling socket so `claimStop` suppresses duplicate local continuations while preserving unclaimed remote `Stop` continuations. Added tests for both orderings. |
| 7 | Medium | Under shared `agy server`, declining auto-arm leaves `(host_pid, host_start, run_id)` unchanged, so same-daemon resume stays suppressed. | **Adopted (§4.5, §5, §6).** Scoped no-nag suppression explicitly to the daemon lifetime for declined sessions (while armed-then-killed sessions still re-arm via changed `run_id`), documented manual `crosstalk wait` recovery, and added tests for both cases. |
| 8 | Medium | Downgrading a `--cold-wake` install to an older binary leaves `"crosstalk-cold-wake"` unrecognized by old `inspectForWrite` and rejected by old `runHook`. | **Adopted (§4.6, §5, §6).** Documented and tested rollback via `crosstalk reinstall antigravity [--no-stop-delivery]` before replacing the binary, plus manual plugin-dir cleanup if already downgraded. |
