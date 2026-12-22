# Antigravity CLI usability

This extends [the standalone adapter](antigravity-research-plan.md). [Spike 26](../spikes/26-antigravity-1.6.md) measured background tool startup and direct parent processes. [Spike 27](../spikes/27-antigravity-live-run.md) verified a reminder and a real mailbox pull after a manual registration. See [decision 0012](../decisions/0012-antigravity-harness-via-hook-mailbox.md).

## Baseline and goals

Claude can register before a tool call through `harness.ClaimSource`. Codex lists sessions and can show a delivery mode. Both load their communication tools and give the model instructions for handling peer messages. The first Antigravity build required a successful first call, loaded only one tool eagerly and hid its deferred delivery behavior until the sender sent a message. In the measured client an ordinary first prompt can run before tools are available.

## Reviewed changes

1. Offer earlier registration on the first ordinary invocation of an explicitly installed standalone session. Use the existing `ServeClaims` and `RegisterSession` path. Leave actual tool calls bound to their own metadata. Accept only an exact top-level pair of conversation identifiers and a valid artifact path, through a live local socket from the same hook executable directly parented by the same verified host. The hook must check its peer before disclosing identifiers. Keep registration on the existing descriptor and refresh path. Never save a hook payload or prompt. The ordinary pre-invocation hook tries registration only when a valid marker is absent. A post-invocation hook can retry registration if the server was late. It always returns an empty object. Keep the 150 millisecond wall-clock budget for each hook. A missed claim leaves the existing manual path available.
2. Keep the measured `agy --no-server` launch requirement. Expose the five core tools eagerly in the plugin. Keep the plugin flat and use the existing server instructions. Use the measured server name and improve the fixed reminder to explain pagination and safe replies. Do not place peer text in hook output. Keep default installation, automatic approvals, idle wake and paid continuation out of scope.
3. Expose `delivery_mode: mailbox` through discovery so peers know the recipient can stay idle. Give an actionable size rejection hint. Respect the existing shell sender exit contract and explain its mailbox acknowledgment. Show setup instructions after install and in check output. Recognize the exact previous generated files for upgrade and uninstall. Any unrecognized file, modification or symlink must survive untouched.

## Verification and rollout

- Prove automatic registration without a tool, nested and malformed suppression, wrong peer rejection, recovery after restart, and no extra turns. Exercise concurrent calls and re-use the two-conversation fixture for asks and replies. Test that other harnesses create no listener. Verify cleanup and bounded failure when the client or server is missing.
- Check generated files with the installed client in a private workspace. Test old and new layout ownership, upgrade flags, unsupported settings, unchanged permission settings, discovery hints and pagination. Use the real client to check prompt-one registration before relying on it.
- The operator approved a temporary signed-in test with a separate binary on 2026-12-22. [Spike 27](../spikes/27-antigravity-live-run.md#signed-in-global-trial) records installation, live peer exchange, upgrade, recovery and removal. Retain the journal and operator-selected permissions.

## Review disposition

Claude reviewed the design. A live no-tool turn on 1.6.2 confirmed that both invocation events carry the project directory, matching root and current conversation identifiers, an artifact directory and invocation zero. Use that directory for naming. Run the host version check in the shim, outside the hook deadline. Use a private socket, verify executable, arguments and common direct parent on both ends, guard registration during refresh and reclaim a stale socket. This assumes trust in the local account and host. Process checks cannot distinguish a genuine hook from the same user arranging identical processes and input.

Keep the exact earlier generated layout recognizable even at the same version so an upgrade can preserve flags and refuse edits. Defer a separate skill directory. Show mailbox delivery in discovery. The operator approved this plan on 2026-12-22. The nested policy allows read-only discovery and refuses all operations as the parent before registration. The earlier policy refused only pulls and replies, leaving subagents able to send and change the parent's name.
