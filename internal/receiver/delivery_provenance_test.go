package receiver

import (
	"context"
	"sync"
	"testing"

	"github.com/GoodOlClint/crosstalk/internal/adapter"
	"github.com/GoodOlClint/crosstalk/internal/journal"
	"github.com/GoodOlClint/crosstalk/internal/msg"
)

type deliveryCaptureAdapter struct {
	*adapter.Fake
	mu         sync.Mutex
	deliveries []adapter.Delivery
}

func (c *deliveryCaptureAdapter) MailSignal(_ context.Context, _ msg.Message, d adapter.Delivery) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.deliveries = append(c.deliveries, d)
	return nil
}

func (c *deliveryCaptureAdapter) last(t *testing.T) adapter.Delivery {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.deliveries) == 0 {
		t.Fatal("expected MailSignal call")
	}
	return c.deliveries[len(c.deliveries)-1]
}

func TestDeliveryProvenance(t *testing.T) {
	e := newMailboxEnv(t)
	cap := &deliveryCaptureAdapter{Fake: e.fake}
	e.r = New(Config{Journal: e.j, Adapter: cap, Self: e.self})

	// 1. Fresh verified local peer agent.
	m1 := newMsg(msg.Inform, "from local peer")
	if r := e.recv(A2A, alice, m1); r.State != adapter.Mailboxed {
		t.Fatalf("local peer: %+v", r)
	}
	d1 := cap.last(t)
	if !d1.VerifiedSender || !d1.SenderPeer || d1.SenderRemote || d1.Replayed {
		t.Fatalf("local peer delivery = %+v", d1)
	}

	// 2. Fresh verified paired-host remote peer agent.
	remotePeer := Sender{Verified: true, AgentID: "remote-1", Name: "peer@box", Host: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", HostAlias: "box"}
	m2 := newMsg(msg.Inform, "from remote peer")
	if r := e.recv(A2A, remotePeer, m2); r.State != adapter.Mailboxed {
		t.Fatalf("remote peer: %+v", r)
	}
	d2 := cap.last(t)
	if !d2.VerifiedSender || !d2.SenderPeer || !d2.SenderRemote || d2.Replayed {
		t.Fatalf("remote peer delivery = %+v", d2)
	}

	// 3. Verified internal CrossTalk notice (e.g., ask expiry): VerifiedSender but NOT SenderPeer.
	internal := Sender{Verified: true, Principal: "crosstalk"}
	m3 := newMsg(msg.Inform, "ask expired")
	if r := e.recv(A2A, internal, m3); r.State != adapter.Mailboxed {
		t.Fatalf("internal notice: %+v", r)
	}
	d3 := cap.last(t)
	if !d3.VerifiedSender || d3.SenderPeer || d3.Replayed {
		t.Fatalf("internal notice delivery = %+v", d3)
	}

	// 4. Verified local CLI send (PrincipalLocalUser): VerifiedSender but NOT SenderPeer.
	cli := Sender{Verified: true, Principal: PrincipalLocalUser}
	m4 := newMsg(msg.Inform, "from cli")
	if r := e.recv(A2A, cli, m4); r.State != adapter.Mailboxed {
		t.Fatalf("cli send: %+v", r)
	}
	d4 := cap.last(t)
	if !d4.VerifiedSender || d4.SenderPeer || d4.Replayed {
		t.Fatalf("cli send delivery = %+v", d4)
	}

	// 5. Resumed submitted task after crash before dispatch: Replayed == true.
	m5 := newMsg(msg.Inform, "submitted before crash")
	strand(t, e, alice.AgentID, m5)
	if err := e.j.Append(journal.Record{Type: journal.TypeTask, TaskID: "task-replay", MessageID: m5.MessageID, ContextID: m5.ContextID, State: journal.StateSubmitted}); err != nil {
		t.Fatal(err)
	}
	recoverAgain(t, e)
	e.r = New(Config{Journal: e.j, Adapter: cap, Self: e.self})
	if r := e.r.Resume(context.Background(), Inbound{Ingress: A2A, Sender: alice, Message: m5}); r.State != adapter.Mailboxed {
		t.Fatalf("resume: %+v", r)
	}
	d5 := cap.last(t)
	if !d5.VerifiedSender || !d5.SenderPeer || !d5.Replayed {
		t.Fatalf("resumed delivery = %+v, want Replayed=true", d5)
	}
}
