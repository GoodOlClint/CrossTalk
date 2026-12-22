package mcpserver

// Hints maps a stable reason or error code to the model's next step.
var Hints = map[string]string{
	"nested":                    "Only list_agents is available in a nested conversation. Leave messaging and session controls to the parent.",
	"too_large":                 "Shorten the message before retrying. Send a summary and a shared file reference if available.",
	"no_such_agent":             "No session has that name or agent_id. Run list_agents again and copy the name or agent_id from a row.",
	"self":                      "That row is this session. Pick another row from list_agents; this session is the one with you: true.",
	"agent_held":                "Another CrossTalk server already serves this session, usually a second install. Tell the user to remove the manual crosstalk MCP entry (claude mcp remove --scope user crosstalk) and restart this session; list_agents still works meanwhile.",
	CodeUnbound:                 "CrossTalk cannot tell which session this call came from, so only list_agents works. Tell the user.",
	CodeNotReady:                "This session is still registering. Retry the call once; if it repeats, call list_agents and tell the user.",
	"unknown_alias":             "No paired host has that name. list_agents shows the paired hosts and their agents; address one as name@host from a row.",
	"remote_native_unsupported": "That session has no CrossTalk and cannot be messaged from another host. Pick a row from list_agents with crosstalk: true, or tell your user.",
	"unpaired_by_peer":          "That host no longer accepts this one. Tell your user to pair the two hosts again; list_agents shows the paired hosts.",
	"gateway_not_running":       "The other host's CrossTalk gateway is not running. Tell your user to start it there, then send_message again.",
	"tls_pin_mismatch":          "The host at that address is not the one that was paired. Tell your user and do not retry send_message.",
	"invalid_name":              "That name cannot be used: 1 to 64 bytes, no @, no control characters, no space at either end, not 16 hex digits, not starting with inbox: in any case. Pick another and call rename again.",
	"name_held":                 "Another live session already has that name. Call list_agents to see who, pick a different name, or retry once if that session has just ended.",
	"inbox_copy":                "That message reached this session as a copy of a message to a role inbox, and only the inbox's responder answers it. Do not reply; use send_message to the sender if you have something to add.",
	"remote_inbox_unsupported":  "An inbox lives on one host and cannot be addressed as inbox:<name>@<host>. Send to inbox:<name> for this host's inbox, or run list_agents and address a session on that host by name@host.",
	"invalid_inbox":             "An inbox name is non-empty and has no @, /, control character or inbox: prefix; release has no inbox form. Fix the name and call attach, detach, grant or claim again, or use detach to leave an inbox.",
	"not_granted":               "The inbox has a live owner and has not granted this session. Ask its owner with send_message to call grant for this session, then call attach again.",
	"ownerless":                 "The inbox has no live owner and this session is not granted. Call claim with inbox:<name> to take it.",
	"not_owner":                 "Only the live owner of the inbox can do that. Call list_agents to see who owns it, and ask the owner to call grant.",
	"inbox_owned":               "The inbox has a live owner, so claim cannot take it. Ask the owner to call grant for this session, then call attach.",
	"no_such_inbox":             "No inbox has that name. Call attach to create it, or fix the name.",
	"not_member":                "That session is not attached to the inbox. Ask it to call attach first, then call grant with owner=true again.",
	"caller_not_primary":        "A subagent cannot attach, detach, grant or claim an inbox. Tell the session that owns this one to do it.",
	"no_such_message":           "No reply route exists for that message_id. Use send_message to the sender instead.",
}

// HintRemoteKind explains remote_kind to the model.
const HintRemoteKind = "command, claim and release reach only sessions on this host in this version. Use send_message with the default kind or ask to reach a session on a paired host."

func hintFor(reason string) string { return Hints[reason] }

func (e *Error) hint() string {
	if e.Hint != "" {
		return e.Hint
	}
	if h := hintFor(e.Reason); h != "" {
		return h
	}
	return hintFor(e.Code)
}

func describe(err error) string {
	out := err.Error()
	if h := toolError(err).hint(); h != "" {
		out += ". " + h
	}
	return out
}

func withHint(out any) any {
	switch r := out.(type) {
	case Result:
		if r.Hint == "" {
			r.Hint = hintFor(r.Reason)
		}
		return r
	case *Result:
		if r != nil && r.Hint == "" {
			r.Hint = hintFor(r.Reason)
		}
	}
	return out
}
