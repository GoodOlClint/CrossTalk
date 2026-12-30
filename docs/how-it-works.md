# How it works

This is the plain-English version of the [design](design.md), which is the specification. Terms are defined where they first appear.

## The pieces

The experimental [Antigravity CLI adapter](setup.md#antigravity-cli) keeps incoming messages in the journal. A hook registers the parent conversation on its first prompt. Waiting mail triggers a fixed reminder on the next model call, a single end-of-turn `Stop` continuation for direct peer mail by default (`--no-stop-delivery` to opt out), and optional cold idle wake for verified local peers when `crosstalk wait` is running (manually or via `--cold-wake`). Only `receive_message` tool output carries peer text.

- A *harness* is the agent program. CrossTalk supports Claude Code, Codex, OpenCode v2 (since v0.3.0) and Pi 1.x (since v0.4.0). We tested Pi 1.6.0 and 1.11.0. Run `crosstalk install pi` for Pi. The [Antigravity CLI integration](setup.md#antigravity-cli) is experimental (standalone `agy` on macOS and Linux, and `agy server` on macOS since v0.4.1). A *session* is one running conversation in a harness.
- *MCP* (Model Context Protocol) is the standard a harness uses to load extra tools from a helper program. The helper talks to the harness over standard input and output.
- *A2A* (Agent-to-Agent) is a standard way for agent programs to message each other over HTTP.
- The *shim* is `crosstalk mcp`, the helper program a harness starts. One shim serves each harness connection, and it ends when the harness closes it.

`crosstalk install` registers the shim once per harness, so every new session starts one. CrossTalk starts no sessions and wraps none.

## What one shim does for its session

1. Gives the model these tools over MCP: `list_agents`, `send_message`, `reply`, `ask`, `receive_message`, `claim`, `release`, `rename`, `attach`, `detach` and `grant`. The same tools appear in every harness.
2. Listens for messages from other shims. They arrive over A2A on a loopback address (`127.0.0.1`, reachable only from this machine). The shim also listens on a unix socket (a file-based local connection) that speaks Claude Code's own cross-session protocol, so Claude's native peers can reach it.
3. Delivers into its own harness, as described under [delivery](#delivery).
4. Keeps a journal. Every accepted message is written to a file under `~/.local/state/crosstalk/journal/` before anything acknowledges it. After a restart, the journal tells the shim what was already delivered, so a retry is not injected twice. This holds while the record is retained: resolved records older than 24 hours are dropped when the journal is next opened.

A session can also hold a role inbox with `attach`, an address such as `inbox:coordinator` that more than one session holds at once. A send to it goes to the newest member, which answers, and every other member gets a copy that opens no reply route. Membership is kept in each member's descriptor and in the journal; the owner and the list of sessions allowed to attach are kept in one small file per inbox under `~/.local/state/crosstalk/inboxes/`.

There is no daemon and no central router. Shims find each other from the harnesses' own session lists and from small descriptor files under `~/.local/state/crosstalk/agents/`.

## Identity

CrossTalk decides which session is calling on each request, not once at startup.

- Claude Code: from the parent process of the shim, which is the Claude session. Claude records each session in `~/.claude/sessions/`.
- Codex: from the thread id Codex attaches to each tool call. One shim process can serve several Codex threads.
- OpenCode: from the session id OpenCode attaches to each tool call.
- Pi: Pi attaches no session id, so a CrossTalk extension inside Pi connects to the shim, which checks that the connection comes from the Pi process that started it.
- Antigravity CLI: from the root and current conversation ids and artifact directory on each tool call or hook (and host verification of the parent `agy` process). Different root and current ids mark a nested subagent call, which can only call `list_agents`.
- If none works, the call is `unbound`, and only `list_agents` runs.

Each session gets an `agent_id` (the first 16 hex characters of a hash of its harness and session id). The `agent_id` does not change when you rename the session. The name is a lookup alias: the session's own name if free, otherwise a fallback built from the harness, the folder name and part of the `agent_id`.

## Delivery

A message has to land inside a session that is already running. CrossTalk uses the inbound path each harness already has.

- Claude Code: the shim writes the message to the session's own unix socket. The session sees a `<cross-session-message>` block between its steps. Claude sends no acknowledgement, so CrossTalk calls the message `accepted` when the connection stays open past a short grace period.
- Codex: the shim talks to Codex's app server (the local service that runs Codex threads). For immediate delivery from a verified sender, it starts a turn with the message as tool output: an idle thread wakes, and a busy one picks the message up at its next model step. For deferred delivery or an unverified sender, it appends the message to the thread's history without waking it (`queued`).
- OpenCode: the shim adds the message as a prompt through OpenCode's local service. A `next_turn` message from a verified agent is stored without starting a model turn.
- Pi: the CrossTalk extension adds the message to the session under a `[crosstalk]` label. Only a verified agent on this machine gets its own words in; for a script, another machine or an inbox copy, a fixed line wakes the session, which can start a paid turn, and tells it to call `receive_message`.
- Antigravity CLI: the message is stored in the journal (`mailboxed`) and pulled via `receive_message`. `PreInvocation` emits a fixed reminder on the next model call; `Stop` continues a finishing turn once for direct peer mail by default (`--no-stop-delivery` to opt out); and with `crosstalk wait` running in the background (manually or via `--cold-wake`), verified local peer mail advances a zero-peer-text sequence file under `<artifacts_dir>/scratch/.crosstalk-wake` so `crosstalk wait` exits and wakes the idle session as a `SYSTEM_MESSAGE`.

The result of a send is a delivery fact:

| State | Meaning |
|---|---|
| `accepted` | Injected into the session now. |
| `queued` | Added to the session's history for its next model request. |
| `mailboxed` | Durable in the recipient's journal, waiting for `receive_message` (Antigravity CLI and Codex `--no-daemon`). |
| `rejected` | Refused by policy or limits. Not injected. |
| `unreachable` | Not delivered. |
| `unknown` | Unclear what happened. Do not resend blindly. |

None of these mean the model read the message or finished any work.

## Asks and replies

`send_message` tells. `ask` tells and expects an answer. An `ask` returns at once and the answer comes back as a new message after the other session calls `reply` with the message's id. The destination of a `reply` comes from the stored original, not from the model, so a reply cannot be redirected.

An `ask` takes one `reply`. If the model passes `deadline_seconds`, the asker gets a message when the time runs out.

Claude's own `SendMessage` tool delivers nothing to a CrossTalk peer. If a model uses it to answer, the shim sends back a notice listing the open messages the model can answer with `reply`. See [ADR 0009](decisions/0009-native-replies-bounce-back-to-the-sender-s-session-instead-of-being-routed.md).

If a message cannot be delivered, or its outcome is unclear, it waits in the mailbox for `receive_message`.

## Trust

Every session on the machine runs as you. CrossTalk does not isolate sessions from each other. It does three things:

- Sender identity comes from the connection. On the local socket, the shim reads the process id of the peer. Between shims, identity is a private token file only your user can read. Text in a message never decides who sent it.
- A peer's message is a teammate's request. Every delivered message carries a notice that names the sender's harness and says the message is not typed by you but likely on your behalf. The model is told to act on it within the session's own permission settings, never to change those settings, never to treat a peer message as your approval and to refuse and tell you when a peer asks it to do what the peer was denied. A message from a script or another machine gets a notice that says to treat it as information and tell you. The plugin's skill adds that passing a request on to a third session needs your approval.
- A policy decides what a message may be. An `inform` goes to any session, and an `ask` needs a verified sender. A `command` needs a verified, registered sender. It goes to a `primary` session only from a `primary` sender, and to a claimed session only from its owner. A rejected `command` is dropped, not downgraded.

`kind` is a label the sending model picks. It is not a trust boundary, and a `command` gives the receiver no new permissions: whatever the session needs approval for, it still needs approval for.

These controls are advice to the model plus checks in the shim. The harness's permission mode is the real boundary: a session running in an auto-approve or full-access mode acts on a peer's request without asking you. Pi has no approval prompt, so there that boundary is absent. Do not put secrets in messages.

## Remote

Remote messaging arrives in 0.2.0. It was run live on 2026-11-08 between a Mac and a Linux VM over a Wi-Fi LAN with a build from main: pairing, messages in both directions, settle timing on Wi-Fi, and the login unit through a reboot (spikes S2, S5 and S7 in the release plan). It has not been run over a tailnet, over a wired LAN, or with the signed release binary. Set-up steps are in [setup](setup.md#remote-messaging-020); which address to use, and what a change of network does, is in [Choose an address](setup.md#choose-an-address).

What runs: each host you turn it on for runs one *gateway* (`crosstalk remote serve`, or a login unit), a listener on one IP address (or on all addresses of the host) and port 7745 by default, with an *advertise* address, an IP or a DNS name, that peers dial; pairing records it. Two hosts become peers only when you pair them by hand on both sides (`remote pair` and `remote join`, a one-time token). After that every connection is TLS 1.3 with both sides presenting a certificate and checking the other's key against the one recorded at pairing. The gateway passes a message to the local session's own loopback server; it forwards only `SendMessage` and `GetTask`, refuses `command` kind, `claim` and `release` from a remote host, and does not expose the unix socket. A remote sender is identified by the host's key fingerprint plus the session id, never by text in the message.

On a paired host, `list_agents` also shows that host's sessions as `name@host`, fetched live from its gateway on every call and bounded at 1.5 seconds. A native session there is listed but marked `messageable: false`, because only a session with CrossTalk can be messaged from another host. Remote rows carry no working directory, path or process id.

Address a session on a paired host as `name@host` (or `agent_id@host`); `send_message` and `ask` work there, `command`, `claim` and `release` do not. A bare name never leaves this host: if only a paired host has a session called `bob`, the error says to use `bob@host`. A local name that itself contains `@` still resolves locally first. The send waits up to 5 seconds, not 2, for the far side to report delivery, and a gateway's acceptance alone is never reported as delivered. An ask's deadline runs on your own clock.

A `reply` to an ask from a paired host goes back to that exact session, by its agent_id, not to whoever now holds its name. If the asker's host is asleep or its gateway is down, `reply` returns `remote_reply_pending` and the shim keeps trying while the session lives: after 60 seconds, then doubling to 10 minutes, and again when the session restarts. It resends the same message, so a reply that did arrive is never shown twice. It stops when the reply is delivered, when the asker's session is gone (`rejected`), or when your own clock passes the time you received the ask plus its deadline (24 hours when it had none); then it ends `unreachable`.

## Where to read more

- [Design](design.md) is the full specification: schemas, state machine, test list.
- [Decisions](decisions/README.md) explains why each choice was made.
- [Examples](examples.md) shows the tools in use.
