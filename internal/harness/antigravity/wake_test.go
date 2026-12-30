package antigravity

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/GoodOlClint/crosstalk/internal/adapter"
	"github.com/GoodOlClint/crosstalk/internal/harness"
	"github.com/GoodOlClint/crosstalk/internal/msg"
	"github.com/google/uuid"
)

func makeTestArtifactsDir(t *testing.T, id string) (appData, artDir string) {
	t.Helper()
	appData = filepath.Join(t.TempDir(), "antigravity-cli")
	artDir = filepath.Join(appData, "brain", id)
	if err := os.MkdirAll(artDir, 0700); err != nil {
		t.Fatal(err)
	}
	return appData, artDir
}

func readWakeJSON(t *testing.T, artDir string) (wakeDoc, string) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(artDir, "scratch", wakeFileName))
	if err != nil {
		t.Fatalf("read wake file: %v", err)
	}
	var doc wakeDoc
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatalf("unmarshal wake file %q: %v", b, err)
	}
	return doc, string(b)
}

func TestWakeNestedIdentifyDoesNotRedirectParentArtifacts(t *testing.T) {
	state := t.TempDir()
	h := NewHarness(state)
	h.host = func(int) bool { return true }

	rootID := uuid.NewString()
	childID := uuid.NewString()
	appData, parentArt := makeTestArtifactsDir(t, rootID)
	childArt := filepath.Join(appData, "brain", childID)
	if err := os.MkdirAll(childArt, 0700); err != nil {
		t.Fatal(err)
	}

	// Register parent via top-level Identify + OpenMailbox.
	topReq := harness.RequestContext{
		ParentPID: os.Getppid(),
		ClaimCwd:  "/tmp/proj",
		Client:    harness.ClientInfo{Name: "antigravity-client"},
		Meta: map[string]any{
			prefix + "root_conversation_id": rootID,
			prefix + "conversation_id":      rootID,
			prefix + "artifacts_dir":        parentArt,
		},
	}
	s, ok, err := h.Identify(t.Context(), topReq)
	if err != nil || !ok || s.Nested {
		t.Fatalf("top Identify = %+v %v %v", s, ok, err)
	}
	b := adapter.Binding{Harness: adapter.Antigravity, SessionRef: rootID}
	if err := h.OpenMailbox(b, false); err != nil {
		t.Fatal(err)
	}
	defer h.CloseMailbox(b)

	// Nested subagent calls list_agents with its own child artifact dir.
	nestedReq := harness.RequestContext{
		ParentPID: os.Getppid(),
		ClaimCwd:  "/tmp/other",
		Client:    harness.ClientInfo{Name: "antigravity-client"},
		Meta: map[string]any{
			prefix + "root_conversation_id": rootID,
			prefix + "conversation_id":      childID,
			prefix + "artifacts_dir":        childArt,
		},
	}
	ns, ok, err := h.Identify(t.Context(), nestedReq)
	if err != nil || !ok || !ns.Nested {
		t.Fatalf("nested Identify = %+v %v %v", ns, ok, err)
	}

	// Eligible local arrival must write only to parent's scratch dir, never child's.
	m := msg.Message{MessageID: msg.NewUUIDv7(), Parts: []msg.Part{{Text: "secret peer text"}}}
	d := adapter.Delivery{Mode: msg.Immediate, Target: b, VerifiedSender: true, SenderPeer: true}
	if err := h.MailSignal(t.Context(), m, d); err != nil {
		t.Fatal(err)
	}
	doc, raw := readWakeJSON(t, parentArt)
	if doc.WakeSeq != 1 || doc.AckSeq != 0 {
		t.Fatalf("parent wake doc = %+v, want wake_seq=1 ack_seq=0", doc)
	}
	if strings.Contains(raw, "secret peer text") || strings.Contains(raw, m.MessageID) {
		t.Fatalf("wake file leaked peer text or message id: %s", raw)
	}
	if _, err := os.Stat(filepath.Join(childArt, "scratch", wakeFileName)); !os.IsNotExist(err) {
		t.Fatalf("nested call redirected wake file into child scratch dir: %v", err)
	}
}

func TestWakeEligibilityAndDrain(t *testing.T) {
	state := t.TempDir()
	h := NewHarness(state)
	h.host = func(int) bool { return true }

	rootID := uuid.NewString()
	_, artDir := makeTestArtifactsDir(t, rootID)
	b := adapter.Binding{Harness: adapter.Antigravity, SessionRef: rootID}
	h.Identify(t.Context(), harness.RequestContext{
		ParentPID: os.Getppid(),
		Client:    harness.ClientInfo{Name: "antigravity-client"},
		Meta: map[string]any{
			prefix + "root_conversation_id": rootID,
			prefix + "conversation_id":      rootID,
			prefix + "artifacts_dir":        artDir,
		},
	})
	// Recovered mail at OpenMailbox must never increment wake_seq.
	if err := h.OpenMailbox(b, true); err != nil {
		t.Fatal(err)
	}
	defer h.CloseMailbox(b)
	doc, _ := readWakeJSON(t, artDir)
	if doc.WakeSeq != 0 || doc.AckSeq != 0 {
		t.Fatalf("OpenMailbox(pending=true) wake doc = %+v, want 0/0", doc)
	}

	// Non-eligible arrivals must never increment wake_seq.
	for _, tc := range []struct {
		name string
		d    adapter.Delivery
	}{
		{"remote-peer", adapter.Delivery{Mode: msg.Immediate, Target: b, VerifiedSender: true, SenderPeer: true, SenderRemote: true}},
		{"role-inbox", adapter.Delivery{Mode: msg.Immediate, Target: b, VerifiedSender: true, SenderPeer: true, Inbox: "ops"}},
		{"inbox-copy", adapter.Delivery{Mode: msg.Immediate, Target: b, VerifiedSender: true, SenderPeer: true, InboxCopy: true}},
		{"replayed", adapter.Delivery{Mode: msg.Immediate, Target: b, VerifiedSender: true, SenderPeer: true, Replayed: true}},
		{"local-cli-send", adapter.Delivery{Mode: msg.Immediate, Target: b, VerifiedSender: true, SenderPeer: false}},
		{"next-turn", adapter.Delivery{Mode: msg.NextTurn, Target: b, VerifiedSender: true, SenderPeer: true}},
		{"unverified", adapter.Delivery{Mode: msg.Immediate, Target: b, VerifiedSender: false, SenderPeer: true}},
	} {
		m := msg.Message{MessageID: msg.NewUUIDv7()}
		if err := h.MailSignal(t.Context(), m, tc.d); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		got, _ := readWakeJSON(t, artDir)
		if got.WakeSeq != 0 {
			t.Fatalf("%s incremented wake_seq to %d", tc.name, got.WakeSeq)
		}
	}

	// Two verified local peer arrivals advance wake_seq to 2.
	id1, id2 := msg.NewUUIDv7(), msg.NewUUIDv7()
	localDel := adapter.Delivery{Mode: msg.Immediate, Target: b, VerifiedSender: true, SenderPeer: true}
	if err := h.MailSignal(t.Context(), msg.Message{MessageID: id1}, localDel); err != nil {
		t.Fatal(err)
	}
	if err := h.MailSignal(t.Context(), msg.Message{MessageID: id2}, localDel); err != nil {
		t.Fatal(err)
	}
	doc, _ = readWakeJSON(t, artDir)
	if doc.WakeSeq != 2 || doc.AckSeq != 0 {
		t.Fatalf("after 2 local arrivals = %+v, want 2/0", doc)
	}

	// Partial pull leaving id2 mailboxed must NOT advance ack_seq yet.
	if err := h.MailPulled(t.Context(), b, true, func() ([]string, error) { return []string{id2}, nil }); err != nil {
		t.Fatal(err)
	}
	doc, _ = readWakeJSON(t, artDir)
	if doc.AckSeq != 0 {
		t.Fatalf("partial pull advanced ack_seq to %d", doc.AckSeq)
	}

	// Full drain advances ack_seq = wake_seq.
	if err := h.MailPulled(t.Context(), b, false, func() ([]string, error) { return nil, nil }); err != nil {
		t.Fatal(err)
	}
	doc, _ = readWakeJSON(t, artDir)
	if doc.WakeSeq != 2 || doc.AckSeq != 2 {
		t.Fatalf("after full drain = %+v, want 2/2", doc)
	}
}

func TestWakePublishRetryRecoveryAndCloseCancel(t *testing.T) {
	origWrite, origInit, origMax := writeWakeFn, wakeRetryInitial, wakeRetryMax
	wakeRetryInitial = 15 * time.Millisecond
	wakeRetryMax = 40 * time.Millisecond
	t.Cleanup(func() {
		writeWakeFn = origWrite
		wakeRetryInitial = origInit
		wakeRetryMax = origMax
	})

	var failCount atomic.Int32
	failCount.Store(2)
	writeWakeFn = func(dir string, doc wakeDoc) error {
		if failCount.Add(-1) >= 0 {
			return errors.New("transient disk error")
		}
		return writeWakeDoc(dir, doc)
	}

	state := t.TempDir()
	h := NewHarness(state)
	h.host = func(int) bool { return true }
	rootID := uuid.NewString()
	_, artDir := makeTestArtifactsDir(t, rootID)
	b := adapter.Binding{Harness: adapter.Antigravity, SessionRef: rootID}
	h.Identify(t.Context(), harness.RequestContext{
		ParentPID: os.Getppid(),
		Client:    harness.ClientInfo{Name: "antigravity-client"},
		Meta: map[string]any{
			prefix + "root_conversation_id": rootID,
			prefix + "conversation_id":      rootID,
			prefix + "artifacts_dir":        artDir,
		},
	})
	if err := h.OpenMailbox(b, false); err != nil {
		t.Fatal(err)
	}
	// Trigger a local arrival while writes are failing; retry timer must publish latest snapshot without another arrival.
	m := msg.Message{MessageID: msg.NewUUIDv7()}
	if err := h.MailSignal(t.Context(), m, adapter.Delivery{Mode: msg.Immediate, Target: b, VerifiedSender: true, SenderPeer: true}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(filepath.Join(artDir, "scratch", wakeFileName)); err == nil {
			var doc wakeDoc
			if json.Unmarshal(b, &doc) == nil && doc.WakeSeq == 1 {
				break
			}
		}
		time.Sleep(15 * time.Millisecond)
	}
	doc, _ := readWakeJSON(t, artDir)
	if doc.WakeSeq != 1 {
		t.Fatalf("retry did not recover wake_seq=1: %+v", doc)
	}

	// Inject permanent failures, then CloseMailbox; retries must stop cleanly.
	var mu sync.Mutex
	var callsAfterClose int
	closed := false
	writeWakeFn = func(string, wakeDoc) error {
		mu.Lock()
		defer mu.Unlock()
		if closed {
			callsAfterClose++
		}
		return errors.New("disk full")
	}
	_ = h.MailPulled(t.Context(), b, false, func() ([]string, error) { return nil, nil })
	h.CloseMailbox(b)
	mu.Lock()
	closed = true
	mu.Unlock()
	time.Sleep(120 * time.Millisecond)
	mu.Lock()
	after := callsAfterClose
	mu.Unlock()
	if after != 0 {
		t.Fatalf("retry timer fired %d times after CloseMailbox", after)
	}
}

func TestStopAndWaiterClaimSerialization(t *testing.T) {
	origPoll := waitPollInterval
	waitPollInterval = 10 * time.Millisecond
	t.Cleanup(func() { waitPollInterval = origPoll })

	state := t.TempDir()
	h := NewHarness(state)
	h.host = func(int) bool { return true }

	rootID := uuid.NewString()
	appData, artDir := makeTestArtifactsDir(t, rootID)
	b := adapter.Binding{Harness: adapter.Antigravity, SessionRef: rootID}
	h.Identify(t.Context(), harness.RequestContext{
		ParentPID: os.Getppid(),
		Client:    harness.ClientInfo{Name: "antigravity-client"},
		Meta: map[string]any{
			prefix + "root_conversation_id": rootID,
			prefix + "conversation_id":      rootID,
			prefix + "artifacts_dir":        artDir,
		},
	})
	if err := h.OpenMailbox(b, false); err != nil {
		t.Fatal(err)
	}
	defer h.CloseMailbox(b)

	zero := 0
	fVal, tVal := false, true
	baseStop := func() stopEvent {
		return stopEvent{
			HookEventName:         "Stop",
			ConversationID:        rootID,
			RootConversationID:    rootID,
			ArtifactDirectoryPath: artDir,
			TerminationReason:     "NO_TOOL_CALL",
			ExecutionNum:          &zero,
			ContinuationActive:    &fVal,
			FullyIdle:             &tVal,
		}
	}

	// Order A: Stop claims local arrival first -> waiter started afterward must NOT wake.
	localDel := adapter.Delivery{Mode: msg.Immediate, Target: b, VerifiedSender: true, SenderPeer: true}
	if err := h.MailSignal(t.Context(), msg.Message{MessageID: msg.NewUUIDv7()}, localDel); err != nil {
		t.Fatal(err)
	}
	if !h.claimStop(baseStop()) {
		t.Fatal("expected Stop to claim local arrival")
	}
	doc, _ := readWakeJSON(t, artDir)
	if doc.WakeSeq != 1 || doc.AckSeq != 1 {
		t.Fatalf("claimStop did not advance ack_seq: %+v", doc)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 80*time.Millisecond)
	defer cancel()
	var out, errBuf bytes.Buffer
	env := map[string]string{
		"ANTIGRAVITY_CONVERSATION_ID":      rootID,
		"ANTIGRAVITY_ROOT_CONVERSATION_ID": rootID,
		"ANTIGRAVITY_APP_DATA_DIR":         appData,
	}
	if code := waitWithEnv(ctx, func(k string) string { return env[k] }, &out, &errBuf); code != 0 {
		t.Fatalf("wait exited %d: %s", code, errBuf.String())
	}
	if out.Len() != 0 {
		t.Fatalf("waiter double-woke after Stop claimed arrival: %q", out.String())
	}

	// Order B: New local arrival -> waiter wakes first -> Stop before pull must be suppressed.
	if err := h.MailSignal(t.Context(), msg.Message{MessageID: msg.NewUUIDv7()}, localDel); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errBuf.Reset()
	if code := waitWithEnv(t.Context(), func(k string) string { return env[k] }, &out, &errBuf); code != 0 || !strings.Contains(out.String(), "receive_message") {
		t.Fatalf("waiter did not wake on arrival 2: code=%d out=%q err=%q", code, out.String(), errBuf.String())
	}
	st, ok := readWaitState(artDir)
	if !ok || st.LastWoken != 2 {
		t.Fatalf("wait state = %+v ok=%v, want last_woken=2", st, ok)
	}
	ev := baseStop()
	ev.WaiterOwner = st.Owner
	ev.WaiterLastWoken = st.LastWoken
	if h.claimStop(ev) {
		t.Fatal("Stop double-claimed local arrival already woken by crosstalk wait")
	}

	// Order B + remote arrival: unclaimed remote message must still allow Stop once.
	remoteDel := adapter.Delivery{Mode: msg.Immediate, Target: b, VerifiedSender: true, SenderPeer: true, SenderRemote: true}
	if err := h.MailSignal(t.Context(), msg.Message{MessageID: msg.NewUUIDv7()}, remoteDel); err != nil {
		t.Fatal(err)
	}
	if !h.claimStop(ev) {
		t.Fatal("Stop suppressed an unclaimed remote peer arrival after local waiter wake")
	}
}
