package adapter

import (
	"context"
	"errors"

	"github.com/GoodOlClint/crosstalk/internal/msg"
)

// ErrNoEndpoint is what Inject wraps when the target session has no harness
// endpoint to deliver to; the receiver refuses an ask on it (§8).
var ErrNoEndpoint = errors.New("no harness endpoint bound")

type State string

const (
	Accepted    State = "accepted"
	Queued      State = "queued"
	Rejected    State = "rejected"
	Unreachable State = "unreachable"
	Unknown     State = "unknown"
	// Mailboxed means durable in the recipient's journal and pullable, not yet handed to the model (ADR 0012, ADR 0028).
	Mailboxed State = "mailboxed"
	// Bounced is a mailbox-entry state only; Inject never returns it.
	Bounced State = "bounced"
)

// Injectable reports whether s is a state Inject may return.
func (s State) Injectable() bool {
	switch s {
	case Accepted, Queued, Rejected, Unreachable, Unknown, Mailboxed:
		return true
	}
	return false
}

type Harness string

const (
	Claude      Harness = "claude"
	Codex       Harness = "codex"
	OpenCode    Harness = "opencode"
	Pi          Harness = "pi"
	Antigravity Harness = "antigravity"
)

type Binding struct {
	Harness         Harness
	SessionRef      string
	HarnessEndpoint string
	HarnessVersion  string
	HarnessPID      int
}

type Delivery struct {
	Mode           msg.Delivery
	Target         Binding
	VerifiedSender bool
	// SenderPeer marks an authenticated peer agent (local registered agent or
	// agent on a paired host); false for internal CrossTalk notices, local CLI
	// sends, and unverified senders.
	SenderPeer bool
	// SenderRemote marks a sender on a paired host.
	SenderRemote bool
	// SenderHarness is the sender's harness name as the transport proved it; "" when unknown.
	SenderHarness string
	// SenderAgentID is the sending agent's agent_id, set only when the sender's shim injects into a session with no CrossTalk binding; "" otherwise.
	SenderAgentID string
	// Inbox is the role inbox the message was addressed to; "" for a direct message.
	Inbox string
	// InboxCopy marks a watcher's copy of an inbox message: informational, with no reply route.
	InboxCopy bool
	// Notice is the notice class the receiver chose for this delivery; "" reads as info.
	Notice msg.NoticeClass
	// ReplyAddress is the target harness's NativeReplyAddress for the
	// injecting agent; "" when it has none.
	ReplyAddress string
	// Replayed marks a pre-dispatch task resumed after restart rather than a
	// fresh arrival.
	Replayed bool
}

type SessionStatus struct {
	Loaded    bool
	Busy      bool
	Reachable bool
}

type Adapter interface {
	Register(ctx context.Context, sessionRef string) (Binding, error)
	Inject(ctx context.Context, m msg.Message, d Delivery) (State, error)
	Status(ctx context.Context, sessionRef string) (SessionStatus, error)
}

// MailSignaler is optionally implemented by an adapter that wants a nudge once
// an entry is durable and pullable. The receiver calls MailSignal after the
// mailboxed record commits, only for an Inject that returned Mailboxed; the
// result never changes the entry's state. Adapters without it get no call.
type MailSignaler interface {
	MailSignal(ctx context.Context, m msg.Message, d Delivery) error
}

// PullSignaler is optionally implemented by an adapter that wants to know a
// pull of target's mailbox ran. The receiver calls MailPulled after every
// successful pull, under its pull lock, so an implementation must not call
// back into the receiver's pull path and should keep its work bounded; more is
// the pull's drain flag, and mailboxed lists the message ids whose entries are
// mailboxed when called.
type PullSignaler interface {
	MailPulled(ctx context.Context, target Binding, more bool, mailboxed func() ([]string, error)) error
}
