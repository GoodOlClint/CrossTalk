package shim

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/GoodOlClint/crosstalk/internal/adapter"
	"github.com/GoodOlClint/crosstalk/internal/identity"
	"github.com/GoodOlClint/crosstalk/internal/journal"
	"github.com/GoodOlClint/crosstalk/internal/mcpserver"
	"github.com/GoodOlClint/crosstalk/internal/msg"
	"github.com/GoodOlClint/crosstalk/internal/receiver"
)

func answer(askID, contextID, text string) msg.Message {
	return msg.Message{MessageID: msg.NewUUIDv7(), InReplyTo: &askID, ContextID: contextID, Kind: msg.Inform, Parts: []msg.Part{{Type: "text", Text: text}}}
}

func TestRejectedMessageDoesNotSuppressDeadline(t *testing.T) {
	w := newWorld(t)
	alice := w.claude(4001, "sess-alice", "alice")
	w.codex.addThread("T-bob", "bob")
	na := w.node(alice.pid, w.lb, nil)
	nb := w.node(1, w.lb, nil)
	nb.ok(thread("T-bob"), "receive_message", map[string]any{})
	askID := na.ok(nil, "ask", send("bob", "question?"))["message_id"].(string)
	st := na.sh.Agent(alice.agentID())
	bob := receiver.Sender{Verified: true, AgentID: identity.AgentID("codex", "T-bob"), Name: "bob"}

	cmd := answer(askID, askID, "not authorized")
	cmd.Kind = msg.Command
	if res := st.Receive(context.Background(), receiver.Inbound{Ingress: receiver.A2A, Sender: receiver.Sender{Verified: true, Principal: receiver.PrincipalLocalUser}, Message: cmd}); res.State != adapter.Rejected {
		t.Fatalf("setup did not reject: %+v", res)
	}
	big := answer(askID, askID, strings.Repeat("x", receiver.DefaultLimits.MaxMessageBytes+1))
	if res := st.Receive(context.Background(), receiver.Inbound{Ingress: receiver.A2A, Sender: bob, Message: big}); res.State != adapter.Rejected {
		t.Fatalf("oversized reply from the asked peer not rejected: %+v", res)
	}
	if st.replied(askID) {
		t.Fatalf("a policy- or admission-rejected message counts as a reply to %s", askID)
	}
}

func TestOnlyAskedPeerInAskContextSuppressesDeadline(t *testing.T) {
	w := newWorld(t)
	alice := w.claude(4001, "sess-alice", "alice")
	w.codex.addThread("T-bob", "bob")
	na := w.node(alice.pid, w.lb, nil)
	nb := w.node(1, w.lb, nil)
	nb.ok(thread("T-bob"), "receive_message", map[string]any{})
	askID := na.ok(nil, "ask", send("bob", "question?"))["message_id"].(string)
	st := na.sh.Agent(alice.agentID())
	carol := receiver.Sender{Verified: true, AgentID: "c3c3c3c3c3c3c3c3", Name: "carol"}
	bob := receiver.Sender{Verified: true, AgentID: identity.AgentID("codex", "T-bob"), Name: "bob"}

	if res := st.Receive(context.Background(), receiver.Inbound{Ingress: receiver.A2A, Sender: carol, Message: answer(askID, askID, "me neither")}); res.State != adapter.Accepted {
		t.Fatalf("carol's message %+v", res)
	}
	if res := st.Receive(context.Background(), receiver.Inbound{Ingress: receiver.A2A, Sender: bob, Message: answer(askID, "other-context", "elsewhere")}); res.State != adapter.Accepted {
		t.Fatalf("bob's other-context message %+v", res)
	}
	if st.replied(askID) {
		t.Fatal("a reply from the wrong peer or context counts")
	}
	nb.ok(thread("T-bob"), "reply", map[string]any{"message_id": askID, "text": "answer"})
	if !st.replied(askID) {
		t.Fatal("bob's reply does not count")
	}
}

func TestMailboxedAskSurvivesRetentionAndAcceptsReply(t *testing.T) {
	w := newWorld(t)
	alice := w.claude(4001, "sess-alice", "alice")
	bob := receiver.Sender{Verified: true, AgentID: identity.AgentID("codex", "T-bob"), Name: "bob"}
	n := w.node(alice.pid, nil, nil)
	n.ok(nil, "receive_message", map[string]any{})
	st := n.sh.Agent(alice.agentID())
	ask := st.newMessage(bob.Name, msg.Ask, msg.Immediate, "question?")
	ask.SentAt = time.Now().Add(-25 * time.Hour)
	ask.DeadlineSeconds = 48 * 3600
	body, err := json.Marshal(ask)
	if err != nil {
		t.Fatal(err)
	}
	r := journal.Record{At: ask.SentAt, Type: journal.TypeOutbound, MessageID: ask.MessageID, ContextID: ask.ContextID, To: bob.AgentID, Kind: string(ask.Kind), State: journal.StateSubmitted, Message: body}
	if err := st.agent.Journal().Append(r); err != nil {
		t.Fatal(err)
	}
	r.State, r.Message = journal.StateMailboxed, nil
	if err := st.agent.Journal().Append(r); err != nil {
		t.Fatal(err)
	}
	n.stop()

	n = w.node(alice.pid, nil, nil)
	n.ok(nil, "receive_message", map[string]any{})
	st = n.sh.Agent(alice.agentID())
	st.mu.Lock()
	armed := st.deadline[ask.MessageID] != nil
	st.mu.Unlock()
	if !armed {
		t.Fatal("missing deadline after restart")
	}
	st.Receive(t.Context(), receiver.Inbound{Ingress: receiver.A2A, Sender: bob, Message: answer(ask.MessageID, ask.ContextID, "yes")})
	if !st.replied(ask.MessageID) {
		t.Fatal("missing receipt for the asked peer's reply")
	}
}

func TestLegacyReplyBodyBecomesReceiptOnReplay(t *testing.T) {
	run := func(t *testing.T, peer string) (*fakeClaude, []journal.Record) {
		w := newWorld(t)
		alice := w.claude(4001, "sess-alice", "alice")
		w.codex.addThread("T-bob", "bob")
		t0 := time.Date(2026, 11, 3, 13, 0, 0, 0, time.UTC)
		na := w.node(alice.pid, pendingTransport{taskID: "task-far"}, func(o *Options) { o.Now = fakeClock(t0) })
		nb := w.node(1, w.lb, nil)
		nb.ok(thread("T-bob"), "receive_message", map[string]any{})
		askID := na.ok(nil, "ask", map[string]any{"to": "bob", "text": "slow?", "deadline_seconds": 60})["message_id"].(string)
		if peer == "" {
			peer = identity.AgentID("codex", "T-bob")
		}
		body, _ := json.Marshal(answer(askID, askID, "legacy"))
		if err := na.sh.Agent(alice.agentID()).agent.Journal().Append(journal.Record{Type: journal.TypeDedupe, Sender: peer, MessageID: msg.NewUUIDv7(), State: string(adapter.Accepted), Message: body}); err != nil {
			t.Fatal(err)
		}
		na.stop()
		n := w.node(alice.pid, nil, func(o *Options) { o.Now = fakeClock(t0.Add(2 * time.Minute)) })
		n.ok(nil, "receive_message", map[string]any{})
		time.Sleep(200 * time.Millisecond)
		return alice, journalRecords(t, w, alice.agentID())
	}
	receipts := func(rs []journal.Record) int {
		c := 0
		for _, r := range rs {
			if r.Type == journal.TypeReceipt {
				c++
			}
		}
		return c
	}

	t.Run("asked peer", func(t *testing.T) {
		alice, rs := run(t, "")
		if len(alice.got()) != 0 || receipts(rs) != 1 {
			t.Fatalf("delivered %q, receipts %d", alice.got(), receipts(rs))
		}
	})
	t.Run("other peer", func(t *testing.T) {
		alice, rs := run(t, "c3c3c3c3c3c3c3c3")
		waitFor(t, "expiry", func() bool { return len(alice.got()) == 1 })
		if receipts(rs) != 0 {
			t.Fatalf("receipts %d", receipts(rs))
		}
	})
}

func TestLegacyReceiptNeedsAdmittedState(t *testing.T) {
	for state, want := range map[string]bool{
		journal.StateSubmitted:      false,
		string(adapter.Rejected):    false,
		journal.StateCanceled:       false,
		string(adapter.Bounced):     false,
		string(adapter.Unreachable): false,
		string(adapter.Accepted):    true,
		string(adapter.Queued):      true,
		string(adapter.Unknown):     true,
	} {
		t.Run(state, func(t *testing.T) {
			w := newWorld(t)
			alice := w.claude(4001, "sess-alice", "alice")
			w.codex.addThread("T-bob", "bob")
			na := w.node(alice.pid, w.lb, nil)
			nb := w.node(1, w.lb, nil)
			nb.ok(thread("T-bob"), "receive_message", map[string]any{})
			askID := na.ok(nil, "ask", send("bob", "question?"))["message_id"].(string)
			st := na.sh.Agent(alice.agentID())
			peer := identity.AgentID("codex", "T-bob")
			m := answer(askID, askID, "legacy")
			m.Kind = msg.Command
			body, _ := json.Marshal(m)
			if err := st.agent.Journal().Append(journal.Record{Type: journal.TypeDedupe, Sender: peer, MessageID: m.MessageID, State: journal.StateSubmitted, Message: body}); err != nil {
				t.Fatal(err)
			}
			if state != journal.StateSubmitted {
				if err := st.agent.Journal().SetDedupeState(peer, m.MessageID, state); err != nil {
					t.Fatal(err)
				}
			}
			if got := st.legacyReceipt(msg.Message{MessageID: askID, ContextID: askID}, peer); got != want || st.replied(askID) != want {
				t.Fatalf("legacy receipt from latest state %s: %v, replied %v; want %v", state, got, st.replied(askID), want)
			}
		})
	}
}

func TestRecoveredReplyDoesNotSettleAsk(t *testing.T) {
	cases := []struct {
		name     string
		text     string
		surfaced bool
	}{
		{"within limits", "late answer", true},
		{"oversized", strings.Repeat("x", receiver.DefaultLimits.MaxMessageBytes+1), false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t)
			alice := w.claude(4001, "sess-alice", "alice")
			w.codex.addThread("T-bob", "bob")
			t0 := time.Date(2026, 11, 3, 13, 0, 0, 0, time.UTC)
			na := w.node(alice.pid, pendingTransport{taskID: "task-far"}, func(o *Options) { o.Now = fakeClock(t0) })
			nb := w.node(1, w.lb, nil)
			nb.ok(thread("T-bob"), "receive_message", map[string]any{})
			askID := na.ok(nil, "ask", map[string]any{"to": "bob", "text": "slow?", "deadline_seconds": 60})["message_id"].(string)
			stranded := answer(askID, askID, c.text)
			body, err := json.Marshal(stranded)
			if err != nil {
				t.Fatal(err)
			}
			peer := identity.AgentID("codex", "T-bob")
			if err := na.sh.Agent(alice.agentID()).agent.Journal().Append(journal.Record{Type: journal.TypeDedupe, Sender: peer, MessageID: stranded.MessageID, State: journal.StateSubmitted, Message: body}); err != nil {
				t.Fatal(err)
			}
			na.stop()

			n := w.node(alice.pid, nil, func(o *Options) { o.Now = fakeClock(t0.Add(2 * time.Minute)) })
			got := n.ok(nil, "receive_message", map[string]any{})
			waitFor(t, "the asker's expiry notice", func() bool { return len(alice.got()) == 1 })
			for _, r := range journalRecords(t, w, alice.agentID()) {
				if r.Type == journal.TypeReceipt {
					t.Fatalf("a recovered message wrote receipt %+v", r)
				}
			}
			surfaced := false
			for _, e := range got["messages"].([]any) {
				entry := e.(map[string]any)
				if entry["message_id"] == stranded.MessageID {
					surfaced = entry["state"] == "recovered"
				}
			}
			if surfaced != c.surfaced {
				t.Fatalf("surfaced %v, want %v: %v", surfaced, c.surfaced, got)
			}
		})
	}
}

func TestRecoveredInformHasNoReplyRoute(t *testing.T) {
	w := newWorld(t)
	alice := w.claude(4001, "sess-alice", "alice")
	na := w.node(alice.pid, w.lb, nil)
	na.ok(nil, "receive_message", map[string]any{})
	stranded := msg.Message{MessageID: msg.NewUUIDv7(), ContextID: "ctx", Kind: msg.Inform, Parts: []msg.Part{{Type: "text", Text: "stranded"}}}
	body, err := json.Marshal(stranded)
	if err != nil {
		t.Fatal(err)
	}
	peer := identity.AgentID("codex", "T-bob")
	if err := na.sh.Agent(alice.agentID()).agent.Journal().Append(journal.Record{Type: journal.TypeDedupe, Sender: peer, MessageID: stranded.MessageID, State: journal.StateSubmitted, Message: body}); err != nil {
		t.Fatal(err)
	}
	na.stop()
	n := w.node(alice.pid, nil, nil)
	n.ok(nil, "receive_message", map[string]any{})
	n.fails(nil, "reply", map[string]any{"message_id": stranded.MessageID, "text": "hello"}, mcpserver.CodeInvalid, ReasonNoSuchMessage)
}
