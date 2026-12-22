# Spike 27 — CrossTalk in a standalone Antigravity session

On 2026-12-22 the local development build delivered a synthetic message to Antigravity CLI 1.6.2 on macOS using Gemini Helium Low. The [research probes](26-antigravity-1.6.md) established the tool and hook shapes. This trial used the actual Go shim, journal, command-line sender and pre-invocation hook.

## Scope

Build `./cmd/crosstalk` into a private temporary directory. Use an isolated workspace plugin with the server key and plugin name both set to `crosstalk`. Set a disposable home for the shim, hook and sender so the trial cannot address the normal CrossTalk directory. Disable automatic refresh in the test shim. Expose only `receive_message`, with eager loading. Leave the client's permission settings unchanged. Keep the terminal capture and transcript private.

## Observations

1. Start `agy --no-server` with a no-tool prompt. After the client responds, ask it to call `mcp_crosstalk_crosstalk_receive_message` with `{}`. The result was an empty page. The new descriptor named the `antigravity` harness and host version 1.6.2. Its marker showed no waiting mail.
2. Send one synthetic reference token from a separate process with `crosstalk send`. The acknowledgment state was `mailboxed`, the journal recorded it and the marker switched to pending. The shell sender currently exits successfully only for `accepted` and `queued`. Inspect the acknowledgment before deciding whether to retry.
3. On the next prompt, ask the model to follow a reminder if present and report the reference token and notice. Supply neither the token nor the tool name. The operator handled the client permission prompts. The model returned the exact token and treated the script sender as information only.
4. Compare the conversation's full transcript, journal and marker. Exactly one system message contained the fixed reminder. The peer token occurred in the tool result and final model reply. Neither the user input nor any system message contained the token. The journal ended in `delivered` and the marker cleared.

The offline `TestAntigravityStandalone` fixture separately exercised a new shim for the same conversation, recovery without collection, nested refusal, the second pull with `possibly_seen` and the empty third pull. It also used two simulated top-level conversations sharing a real shim to check isolation, an authenticated ask, refusal of a nested reply and delivery of the parent’s reply with the original identifier. `TestLimitedMailboxRoundTrip` used the shared shim test harness for escaped text, page splitting and rejection of oversized messages.

## First-prompt registration

On 2026-12-22 a separate no-tool prompt on the same client produced both `PreInvocation` and `PostInvocation` events. They shared a parent process, matching root and current conversation identifiers, a matching artifact directory and invocation number zero. Both supplied the working directory of the test project. The server process had previously reported the plugin directory as its working directory.

With the [usability changes](../plans/antigravity-usability.md), start a fresh standalone session in a private workspace, configure the five core tools for eager loading and omit the name override. Give the client a single prompt to answer `READY` without tools. The transcript contained just that prompt and the response. The shim registered one Antigravity 1.6.2 descriptor with the project directory and a project-based name. Send a new synthetic reference token from a separate process in the same disposable home. The acknowledgment was `mailboxed`, the pending marker advanced and the idle session stayed idle.

On the next operator prompt, the client received one fixed reminder and called `receive_message` once. The model reported the exact token and the notice identifying the script sender as informational. The token appeared only in the tool result and model reply. The journal recorded `delivered` and the pending marker cleared. The transcript contained two user prompts and no automatic turn.

The process fixture now covers registration from the second hook, recovery on the first hook before any tool use, concurrent registration and discovery for another conversation, shared-host refusal and a blocked version check that finishes after the hook exits. The socket tests check withholding identifiers from an unverified listener, preserving a live listener and a regular file, and replacing an abandoned socket. An actual binary refresh still needs live coverage.

## Signed-in global trial

On 2026-12-22 the operator approved a temporary install into the signed-in profile. The global plugin directory was absent. Use a separate absolute binary directory, leave the Homebrew executable in place and keep the permission settings under operator control. The version, plugin ownership and tool handshake checks passed. The shell still resolved the Homebrew command as expected. Existing remote gateway warnings were unrelated to local delivery.

The scenario numbers below refer to the [acceptance plan](../plans/antigravity-research-plan.md).

| Scenario | Observed result |
|---|---|
| L1, installation and permission scope | The global plugin registered on the first ordinary prompt without a tool call. After the operator persisted individual tool approvals, a fresh session called `crosstalk_crosstalk/list_agents` without a prompt. A separate workspace server exposing `crosstalk/list_agents` prompted. The operator declined and the control log contained no tool call. This checks a distinct server name. The installer separately refuses an exact global name collision. |
| L2 and L4, idle delivery | Sends from a registered Codex session returned `mailboxed`. A later user prompt led to a reminder and collection. No message started a turn. Older 0.3.0 senders displayed `reachable: false` while still delivering to the registered address. The development build reported a reachable mailbox. |
| L3 and L10, mid-turn and nested calls | A verified message arrived after a listing during an active turn. A reminder preceded the next model step. A real subagent's pull returned `rejected` with reason `nested`. The parent received another reminder on return and collected the intact token in the same turn. |
| L5 to L7, peer questions | A Claude Code session asked Antigravity and displayed the requested reply. Antigravity asked Codex, which received a verified ask and returned a mailboxed reply. A second Antigravity session asked the first and collected its reply with the original identifier. The answering journals recorded completion. |
| L8, clean exit and recovery | The signed-in client exited normally. Both addresses disappeared. A send to the closed target returned `no_such_agent`. Starting a new standalone process with `--conversation` restored the original address and reminded the parent on its first prompt. It read the waiting Codex reply, recognized repeated entries tagged `possibly_seen`, and answered an open ask. Codex received the verified reply referencing the original ask. |
| L9, conversation isolation | After `/clear`, the new conversation registered separately and returned an empty page. The old conversation still had pending mail and retained its name while the original process stayed open. |
| L11, paging | One short message, two long messages and an ask arrived before collection. The parent used two pulls, reported the exact beginning and ending codes from both long messages, and answered the ask. The codes appeared in the tool results and final response. No peer body appeared in the reminder or user input. |

### Upgrade and recovery

An isolated install of either Pi or Antigravity used to miss automatic refresh because only the Claude and Codex adapters listed registered executable paths. The regression test failed for each adapter alone. Each now lists its exact generated command. An edited plugin, a different binary path or an explicit opt-out fails the arming check.

Install the updated build with refresh enabled at the same temporary path. Start a fresh client, register and replace the binary with a different build of the same version. The shim kept its process identifier and start time, the host process and conversation stayed the same, and the registration and marker owner changed. A verified post-upgrade send returned `mailboxed` and advanced the new marker. The same session retrieved the token on the next prompt without restarting.

The standalone test fixture now kills its own shim after a pull marks an ask delivered. A send to the dead target fails. A fresh shim replays the ask once with `possibly_seen` and answers through the original route. This simulates losing the result before the model reads it. It does not reproduce a client interrupt during a live model call.

### L12, removal during an active session

Before uninstall, verify hashes for the three generated files and the temporary binary. CrossTalk's named uninstall removed the plugin, temporary binary and matching upgrade marker. The Homebrew binary, shared server configuration and global configuration matched their pre-install hashes. The operator persisted tool approvals during the trial. The permissions file remained byte-identical across uninstall, so those choices were preserved. The running client then answered another no-tool prompt correctly after the test binary disappeared. The log did not show whether the missing hook ran.

## Limits

The shared server, automatic permission grants, idle wake and automatic continuation remain outside the approved scope. CrossTalk manages its own files directly. The native plugin manager's uninstall command was not exercised.
