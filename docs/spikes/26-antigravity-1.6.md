# Spike 26 — Antigravity 1.6.2 on macOS

Research in progress on 2026-12-22 against CrossTalk `a17f061`. [Plan and remaining gates](../plans/antigravity-research-plan.md). No CrossTalk adapter was installed. Temporary workspaces contained a local Model Context Protocol (MCP) server and hooks. The first probe returned fixed labels and empty hook responses. The second returned synthetic mailbox entries and a fixed reminder. The probe excluded prompts and tool arguments from its event log. The identifiers below are synthetic.

## Reproducing the probes

Run `python3 -I probes/antigravity/check.py` from the repository root for the offline check. The [probe](../../probes/antigravity/probe.py) is the cleaned-up version of the temporary script used below. Copy it into a private scratch directory outside the workspace. Its adjacent `events.jsonl` contains process and conversation identifiers and artifact paths. Keep that raw file private.

For the standalone test, configure `.agents/mcp_config.json` in an empty workspace. Replace both example paths with absolute paths on the test machine.

```json
{"mcpServers":{"s4probe":{"command":"/path/to/python3","args":["-I","/private/scratch/probe.py","workspace"]}}}
```

In `.agents/hooks.json`, configure a named command hook running `/path/to/python3 -I /private/scratch/probe.py hook` for `SessionStart`, `PreInvocation` and `Stop`. Ask for one call of `probe_ping` on `s4probe`. Compare the event order and parent processes. Count a successful call only when the event log and returned label agree.

For the collision test use a separate workspace. Give the plain server and the plugin server the key `crosstalk`, using the final script argument `global` for the plain control and `plugin` for the plugin. The labels identify the processes regardless of where the configuration lives. Place the plugin in `.agents/plugins/crosstalk/` with a `plugin.json` naming it `crosstalk`, its own `mcp_config.json` and a root-level `hooks.json` for `PreInvocation`. Set `tools.probe_ping.eager` on the plugin server. The trial uses a session-only permission for `mcp(crosstalk_crosstalk/probe_ping)`. Require a plugin call with no permission prompt and a separate prompt for the plain server.

For the size test, use a new copy of the script. Put the value of the Go constant [Instructions](../../internal/mcpserver/server.go) in `instructions.txt` next to it. Use the same plugin layout with server argument `size`, hook argument `reminder` and eager loading for `receive_message`. Omit the plain server. Allow just `mcp(crosstalk_crosstalk/receive_message)` for the session. Ask for a call with `{}` followed by one with `{"limit":1}` and for the visible end markers without reading any files. Compare each saved output with its corresponding step in the full transcript.

## S4 — Process ownership and lifetime

The installed Homebrew command replaces itself with the `antigravity` executable. Both reported 1.6.2. The account had neither `sharedServer` nor `agentViewOnStart` configured. [Google documents standalone as the default](https://antigravity.google/docs/cli/reference/). The following checks concern tool process lifetime. Delivery, stale names and duplicate registration need the actual shim in the live acceptance run.

| Launch | Observation | What remains open |
|---|---|---|
| Default | With the shared server inactive, the interactive executable directly parented both the workspace tool server and the hooks. The same tool process served the follow-up prompt. | Cold resume and conversation changes. |
| `--no-server` | The idle client showed no tool startup. In a separate workspace a first prompt started both probe servers and the plugin hook as direct children of the interactive executable. | Test cold resume and conversation changes. |
| `--server` | An isolated home without a server refused attachment. Starting a shared server in that home required sign-in. With the existing sign-in, a temporary foreground server reported 1.6.2 and directly parented the workspace tool process and the hooks. | No shared-mode tool call reached the probe on the first prompt. |
| Shared client closed | With a second client open, closing the first terminal left the tool process alive. Reopening the original conversation by identifier restored the transcript without a second tool initialization. Stopping the idle test server closed the tool stream. | A restored transcript alone does not prove ownership of a later tool call. Repeat with the selected packaging. |

The MCP client identified itself as `antigravity-client` version `v1.0.0`. Use the host executable for product version checks. The probe observed `server/discover`, `initialize`, `notifications/initialized` and `tools/list` before the first `SessionStart`. A listed tool was insufficient evidence that the model could find it on the first request.

A temporary Go test used `internal/ownerproof` on both standalone plugin sessions. The process start time stayed stable across the reads. The executable matched the mapped `antigravity` binary and the first argument after the executable was `--no-server`. The installed `agy` is a shell wrapper and has a different file identity. Checking the running process against the wrapper would incorrectly reject both sessions.

## Top-level observations

The default session first answered that the tool was unavailable. A follow-up explicitly requesting built-in discovery and `call_mcp_tool` returned `pong workspace`. The initial shared-client prompt with discovery wording also reported unavailable. The trials changed both timing and wording. Neither isolates a cause. Gemini Helium Low received three synthetic user prompts across the two sessions. The hooks recorded four model invocations, counting a second invocation after the successful tool call.

The successful call carried these three keys in its request metadata. Both identifiers were equal to the hook identifiers, and the artifact directory ended in the current conversation identifier.

```json
{
  "antigravity.google/root_conversation_id": "11111111-1111-4111-8111-111111111111",
  "antigravity.google/conversation_id": "11111111-1111-4111-8111-111111111111",
  "antigravity.google/artifacts_dir": "/example/.gemini/antigravity-cli/brain/11111111-1111-4111-8111-111111111111"
}
```

`SessionStart`, `PreInvocation` and `Stop` supplied `conversationId`, `rootConversationId` and `artifactDirectoryPath`. The first model call in each prompt had `invocationNum` zero. The call following the tool result had value one. Each observed `Stop` had `executionNum` zero, `continuationActive` false, `fullyIdle` true and `terminationReason` equal to `NO_TOOL_CALL`. These are ordinary top-level turns.

## Discovery evidence

The local command `agy changelog` on 1.6.2 explicitly describes `antigravity/alwaysLoad` on a tool in `tools/list`. It also describes on-demand tool results above a size threshold being saved to a file. Probe both routes for complete inline bodies and notices before choosing a page bound. Check an oversized single entry separately. A file path alone cannot count as delivery of the peer text.

The default launch logged user input about 57 milliseconds before the tool process logged `tools/list`. That listing preceded `PreInvocation` by about 31 milliseconds. The shared launch also logged input before tool listing. These timestamps do not show when Antigravity prepared the model's tool catalog. Test an ordinary first prompt after opening a client and compare [eager loading in the server configuration](https://antigravity.google/docs/mcp/) with the default on-demand behavior.

## S1 — Local plugin checks

With a disposable home and no sign-in, `agy plugin validate <dir> --strict --json` recognized one tool server and one hook in a native plugin with a root-level `hooks.json`. The only finding concerned the default icon. Validation also passed with `tools.probe_ping.eager` set to true. Validation alone cannot show whether the client honors this setting.

`agy plugin install <dir>` installed the three files unchanged in the disposable home and created `config/import_manifest.json` outside the plugin directory. Include that manifest in ownership checks. `agy plugin list --json` showed an enabled plugin with server key `crosstalk`. In the plugin-only case `agy mcp list` reported no configured servers. After adding a harmless global server with the same key, only the global command appeared in that listing. Neither listing proves the permission match. Verify the actual process receiving the call and record whether the other tool still needs approval.

In a signed-in `--no-server` workspace, the native plugin and a separate workspace server each declared the key `crosstalk`. Each exposed only `probe_ping`. The plugin enabled eager loading for that tool. The client loaded both processes and ran the plugin's `PreInvocation` hook. It wrote two distinct schemas under `mcp/crosstalk_crosstalk/` and `mcp/crosstalk/`. The launch prompt named the plugin tool directly but returned “unavailable” without a tool call. The fixture tests a workspace collision. A collision with a global server still needs a signed-in isolated profile.

A second disposable home contained only the three files placed directly in `config/plugins/crosstalk/` under `~/.gemini`. The read-only plugin listing reported an enabled plugin with the server and hook. The configuration directory still contained only `plugins/`. Direct placement avoids managing the shared import manifest. Live signed-in global use and removal are unverified.

### Permission result for the workspace collision

The second prompt requested the plugin first and the plain workspace server second. The client log showed the single session rule `mcp(crosstalk_crosstalk/probe_ping)`. The hook recorded three model calls for this prompt, numbered 0, 1 and 2. The probe log, permission log and displayed labels agreed.

| Target | Observed sequence | Returned label |
|---|---|---|
| Plugin tool `mcp_crosstalk_crosstalk_probe_ping` | The plugin process received `tools/call` before the first permission prompt. | `pong plugin` |
| Plain `crosstalk/probe_ping` | Antigravity displayed a confirmation. Only after approval did the plain workspace process receive `tools/call`. | `pong global` |

Both calls carried the same top-level conversation and root identifiers. The word `global` in the second label identifies the probe script argument. The live control was configured in the workspace. The measured plugin server name is `crosstalk_crosstalk`. The plugin used eager loading and the control used on-demand loading. This run establishes the observed behavior of that combination. It does not establish how a wildcard permission or a global installation behaves.

## S3 — Parent and child identity

In the same plugin session, ask the parent to call the plugin tool once and delegate the same call to one subagent. Both returned `pong plugin`. Both requests reached the same process with the same parent process. The root identifier remained constant. The child supplied a different current identifier in both the tool metadata and all three of its `PreInvocation` hooks. Both observed identifiers were version 4 universally unique identifiers. The artifact directory followed the **current** conversation.

```json
{
  "antigravity.google/root_conversation_id": "11111111-1111-4111-8111-111111111111",
  "antigravity.google/conversation_id": "22222222-2222-4222-8222-222222222222",
  "antigravity.google/artifacts_dir": "/example/.gemini/antigravity-cli/brain/22222222-2222-4222-8222-222222222222"
}
```

For this one prompt the seven `PreInvocation` events were parent 0, 1, 2, child 0, 1, 2, then parent 0. The number is the client's `invocationNum` counter. Zero also occurs when the parent resumes within a prompt. A reminder may therefore repeat while mail remains pending. Child invocations must leave the parent's reminder state untouched. The plugin registered no `Stop` hook, so this exercise says nothing about nested continuations.

## S2 — Reminder and result size

With the size probe on Gemini Helium Low, the launch prompt and follow-up each produced a `SYSTEM_MESSAGE` step with the exact reminder. The hook returned the following structure only for a top-level invocation with counter zero.

```json
{"injectSteps":[{"systemMessage":{"systemMessage":"CrossTalk: message(s) waiting. Call the MCP tool receive_message on server crosstalk_crosstalk."}}]}
```

The first response named the server and tool from the reminder but reported them unavailable. The follow-up named the fully qualified tool and both calls reached the probe. The hooks recorded four model invocations across these two prompts. The probe returned matching text and structured data with a random end marker for each body.

| Encoded result size in bytes | Contents | Evidence in the full tool step |
|---|---|---|
| 7,796 | Two bodies of 3,800 bytes each plus notices and fields | The complete saved output occurred verbatim in the step. Both markers were reported. |
| 20,585 | One body of 20,480 bytes plus notice and fields | A file reference and a preview replaced the full result. The middle was missing. The model still reported the correct end marker. |

The client saved a file in both cases. Neither file creation nor a correct end marker establishes delivery. Compare the saved body against `transcript_full.jsonl` in the disposable conversation. The shorter `transcript.jsonl` independently elided content in both cases. These samples establish neither an exact cutoff nor a guarantee for other token densities. Retest escaped and dense text with the real tool. A recovery test needs a real journal.

## S4 and S5 — First prompt and cold resume

In the manual control the client sat idle for over 15 minutes. No probe process started until the first input. The first prompt used the exact discovery wording that had succeeded on a follow-up in the earlier default session. The probe logged `tools/list` about 31 milliseconds before `PreInvocation`. The model reported no discovery tool and the probe received no call.

The installed `agy changelog` entry for 1.1.9 describes asynchronous tool server initialization for interactive sessions. That explains why an idle wait before user input cannot establish readiness. Neither the client's tool listing nor an eager tool declaration proves availability to a particular model invocation.

On normal exit from the size test, the probe recorded end of input. Starting a new standalone client with `--conversation` for the same root created a new process and listed its tools. Both hooks in the resumed prompt carried the original conversation identifier. The client displayed a tool attempt followed by an unknown-tool error. The probe logged no call. A tool label in the terminal is insufficient proof of delivery. Test binding and journal recovery only after a successful tool call in the new process.

The next manual prompt reached the newly started tool process. The root identifier matched the original. The full transcript contained the complete new 7,796-byte page and both fresh markers appeared in the reply. This verifies access on a later prompt. The synthetic probe has no CrossTalk journal to recover.

## S6 — Broken hooks

In a separate workspace configure six named `PreInvocation` commands with two-second timeouts. Use a missing executable, exit status 1, invalid JSON, an unknown top-level field (`additionalContext`), a plain string in place of the nested `systemMessage` object and a five-second sleep. Ask for a fixed response with no tools. The client loaded all six hooks and logged a distinct failure for each, including a timeout after two seconds. The turn still returned the requested `PROBE_OK`. This test covers workspace hook failures. It does not measure the CrossTalk hook's own input and time limits.

## Research boundaries

The live tests use isolated workspace configuration and the existing login. The disposable home is for credential-free installation checks. No credentials were copied. Raw terminal output, local paths, timestamps and original conversation identifiers stay out of the repository. Enforcement of nested restrictions requires tests against the adapter. Shared-server messaging and paid continuation behavior remain untested.
