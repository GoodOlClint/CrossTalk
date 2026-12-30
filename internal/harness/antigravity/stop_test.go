package antigravity

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/GoodOlClint/crosstalk/internal/adapter"
	"github.com/GoodOlClint/crosstalk/internal/msg"
)

func validStopEvent(id string) stopEvent {
	zero := 0
	no := false
	yes := true
	return stopEvent{
		HookEventName:         "Stop",
		ConversationID:        id,
		RootConversationID:    root,
		ArtifactDirectoryPath: brain + id,
		TerminationReason:     "NO_TOOL_CALL",
		ExecutionNum:          &zero,
		ContinuationActive:    &no,
		FullyIdle:             &yes,
	}
}

func TestStopEligibility(t *testing.T) {
	dir := t.TempDir()
	h := NewHarness(dir)
	b := adapter.Binding{SessionRef: root, HarnessPID: os.Getppid(), Harness: adapter.Antigravity}

	// Recovered mail at OpenMailbox is never eligible for Stop continuation.
	if err := h.OpenMailbox(b, true); err != nil {
		t.Fatal(err)
	}
	defer h.CloseMailbox(b)
	if h.claimStop(validStopEvent(root)) {
		t.Fatal("recovered mail triggered stop continuation")
	}

	// Ineligible arrivals must never arm Stop continuation.
	ineligible := []struct {
		name string
		m    msg.Message
		d    adapter.Delivery
	}{
		{"replayed peer", msg.Message{MessageID: "m-replay"}, adapter.Delivery{Mode: msg.Immediate, Target: b, VerifiedSender: true, SenderPeer: true, Replayed: true}},
		{"internal notice", msg.Message{MessageID: "m-internal"}, adapter.Delivery{Mode: msg.Immediate, Target: b, VerifiedSender: true, SenderPeer: false}},
		{"unverified", msg.Message{MessageID: "m-unver"}, adapter.Delivery{Mode: msg.Immediate, Target: b, VerifiedSender: false, SenderPeer: false}},
		{"next_turn", msg.Message{MessageID: "m-defer"}, adapter.Delivery{Mode: msg.NextTurn, Target: b, VerifiedSender: true, SenderPeer: true}},
		{"inbox", msg.Message{MessageID: "m-inbox"}, adapter.Delivery{Mode: msg.Immediate, Target: b, VerifiedSender: true, SenderPeer: true, Inbox: "ops"}},
		{"inbox copy", msg.Message{MessageID: "m-copy"}, adapter.Delivery{Mode: msg.Immediate, Target: b, VerifiedSender: true, SenderPeer: true, InboxCopy: true}},
		{"empty id", msg.Message{}, adapter.Delivery{Mode: msg.Immediate, Target: b, VerifiedSender: true, SenderPeer: true}},
	}
	for _, tc := range ineligible {
		if err := h.MailSignal(t.Context(), tc.m, tc.d); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if h.claimStop(validStopEvent(root)) {
			t.Fatalf("%s triggered stop continuation", tc.name)
		}
	}

	// Verified direct local peer immediate message IS eligible (once).
	if err := h.MailSignal(t.Context(), msg.Message{MessageID: "m-local"}, adapter.Delivery{Mode: msg.Immediate, Target: b, VerifiedSender: true, SenderPeer: true}); err != nil {
		t.Fatal(err)
	}
	if !h.claimStop(validStopEvent(root)) {
		t.Fatal("local peer immediate did not trigger stop continuation")
	}
	if h.claimStop(validStopEvent(root)) {
		t.Fatal("duplicate stop continuation for same continueSeq")
	}

	// Verified direct paired-host remote peer immediate message IS eligible.
	if err := h.MailSignal(t.Context(), msg.Message{MessageID: "m-remote"}, adapter.Delivery{Mode: msg.Immediate, Target: b, VerifiedSender: true, SenderPeer: true, SenderRemote: true}); err != nil {
		t.Fatal(err)
	}
	if !h.claimStop(validStopEvent(root)) {
		t.Fatal("remote peer immediate did not trigger stop continuation")
	}

	// Pulling the eligible message while an ineligible message stays mailboxed
	// keeps Pending true but clears Stop eligibility.
	if err := h.MailSignal(t.Context(), msg.Message{MessageID: "m-pullme"}, adapter.Delivery{Mode: msg.Immediate, Target: b, VerifiedSender: true, SenderPeer: true}); err != nil {
		t.Fatal(err)
	}
	if err := h.MailPulled(t.Context(), b, true, func() ([]string, error) { return []string{"m-inbox"}, nil }); err != nil {
		t.Fatal(err)
	}
	if !h.mail[root].Pending {
		t.Fatal("expected Pending=true while m-inbox remains")
	}
	if h.claimStop(validStopEvent(root)) {
		t.Fatal("drained eligible message still triggered stop continuation")
	}
}

func TestStopStaleMarkerAfterFailedPublish(t *testing.T) {
	dir := t.TempDir()
	h := NewHarness(dir)
	b := adapter.Binding{SessionRef: root, HarnessPID: os.Getppid(), Harness: adapter.Antigravity}
	if err := h.OpenMailbox(b, false); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = os.Chmod(h.dir, 0700)
		h.CloseMailbox(b)
	}()
	if err := h.MailSignal(t.Context(), msg.Message{MessageID: "m-1"}, adapter.Delivery{Mode: msg.Immediate, Target: b, VerifiedSender: true, SenderPeer: true}); err != nil {
		t.Fatal(err)
	}
	// Make the marker directory read-only so publish fails on pull, simulating
	// a stale on-disk marker before the 1 s retry timer fires.
	if err := os.Chmod(h.dir, 0500); err != nil {
		t.Fatal(err)
	}
	if err := h.MailPulled(t.Context(), b, false, func() ([]string, error) { return nil, nil }); err == nil {
		t.Skip("filesystem ignored 0500 directory mode (running as root?)")
	}
	if h.claimStop(validStopEvent(root)) {
		t.Fatal("stale marker after failed publish triggered stop continuation")
	}
}

func TestStopSuppressesDuplicatePreInvocation(t *testing.T) {
	dir := t.TempDir()
	h := NewHarness(dir)
	b := adapter.Binding{SessionRef: root, HarnessPID: os.Getppid(), Harness: adapter.Antigravity}
	if err := h.OpenMailbox(b, false); err != nil {
		t.Fatal(err)
	}
	defer h.CloseMailbox(b)

	runPre := func(n int) string {
		t.Helper()
		payload, _ := json.Marshal(map[string]any{"hookEventName": "PreInvocation", "rootConversationId": root, "conversationId": root, "artifactDirectoryPath": brain + root, "invocationNum": n})
		var out bytes.Buffer
		Hook(bytes.NewReader(payload), &out, dir)
		return strings.TrimSpace(out.String())
	}

	if err := h.MailSignal(t.Context(), msg.Message{MessageID: "m-1"}, adapter.Delivery{Mode: msg.Immediate, Target: b, VerifiedSender: true, SenderPeer: true}); err != nil {
		t.Fatal(err)
	}
	if !h.claimStop(validStopEvent(root)) {
		t.Fatal("expected stop continuation")
	}
	// Spike S7: Antigravity runs PreInvocation(invocationNum: N+1) right after Stop.
	if got := runPre(1); got != "{}" {
		t.Fatalf("PreInvocation(1) after Stop emitted duplicate reminder: %s", got)
	}
	// A brand-new message arriving during the continuation must still remind.
	if err := h.MailSignal(t.Context(), msg.Message{MessageID: "m-2"}, adapter.Delivery{Mode: msg.Immediate, Target: b, VerifiedSender: true, SenderPeer: true}); err != nil {
		t.Fatal(err)
	}
	if got := runPre(1); got != reminder {
		t.Fatalf("PreInvocation(1) missed new arrival during continuation: %s", got)
	}
}

func TestStopHookSocketConcurrencyAndGuards(t *testing.T) {
	state, err := os.MkdirTemp("/tmp", "agystop")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(state)

	h := NewHarness(state)
	b := adapter.Binding{SessionRef: root, HarnessPID: os.Getppid(), Harness: adapter.Antigravity}
	if err := h.OpenMailbox(b, false); err != nil {
		t.Fatal(err)
	}
	defer h.CloseMailbox(b)

	// Stub peerVerifier for in-process Unix socket testing (real OS peercred
	// mutual verification is exercised end-to-end by TestAntigravityStandalone).
	orig := peerVerifier
	peerVerifier = func(_ *net.UnixConn, _ int, args ...string) bool {
		return slices.Equal(args, []string{"mcp"}) || slices.Equal(args, []string{"hook", "antigravity", "stop"})
	}
	t.Cleanup(func() { peerVerifier = orig })

	ln, err := listen(h.dir, claimPath(h.dir, os.Getppid()))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = h.serveClaimsListener(ctx, ln, os.Getppid(), nil)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})

	callStop := func(payload []byte) string {
		var out bytes.Buffer
		if code := StopHook(bytes.NewReader(payload), &out, state); code != 0 {
			t.Fatalf("StopHook exit code %d", code)
		}
		return strings.TrimSpace(out.String())
	}

	// Signal one eligible message and race two concurrent StopHook calls.
	if err := h.MailSignal(t.Context(), msg.Message{MessageID: "m-race"}, adapter.Delivery{Mode: msg.Immediate, Target: b, VerifiedSender: true, SenderPeer: true}); err != nil {
		t.Fatal(err)
	}
	good, _ := json.Marshal(validStopEvent(root))
	var wg sync.WaitGroup
	results := make([]string, 2)
	for i := range results {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			results[idx] = callStop(good)
		}(i)
	}
	wg.Wait()
	wins := 0
	for _, r := range results {
		switch r {
		case stopContinue:
			wins++
		case "{}":
		default:
			t.Fatalf("unexpected StopHook output: %s", r)
		}
	}
	if wins != 1 {
		t.Fatalf("concurrent StopHook wins = %d, want 1 (%v)", wins, results)
	}

	// Guard failures must all fail open with "{}" even when an eligible message is pending.
	if err := h.MailSignal(t.Context(), msg.Message{MessageID: "m-guard"}, adapter.Delivery{Mode: msg.Immediate, Target: b, VerifiedSender: true, SenderPeer: true}); err != nil {
		t.Fatal(err)
	}
	one := 1
	yes := true
	no := false
	nested := validStopEvent(child)
	contActive := validStopEvent(root)
	contActive.ContinuationActive = &yes
	execOne := validStopEvent(root)
	execOne.ExecutionNum = &one
	notIdle := validStopEvent(root)
	notIdle.FullyIdle = &no
	errTerm := validStopEvent(root)
	errTerm.TerminationReason = "ERROR"
	withErr := validStopEvent(root)
	withErr.Error = "failed"
	missingExec := validStopEvent(root)
	missingExec.ExecutionNum = nil
	wrongEvent := validStopEvent(root)
	wrongEvent.HookEventName = "PreInvocation"

	for name, ev := range map[string]stopEvent{
		"nested":             nested,
		"continuationActive": contActive,
		"executionNum":       execOne,
		"notIdle":            notIdle,
		"terminationReason":  errTerm,
		"error":              withErr,
		"missingExec":        missingExec,
		"wrongEvent":         wrongEvent,
	} {
		raw, _ := json.Marshal(ev)
		if got := callStop(raw); got != "{}" {
			t.Fatalf("guard %s returned %s, want {}", name, got)
		}
	}

	// Malformed, oversized, and stalled stdin must fail open cleanly within timeout.
	for _, bad := range []string{"{", "{}", strings.Repeat("a", 65537)} {
		if got := callStop([]byte(bad)); got != "{}" {
			t.Fatalf("invalid input returned %s", got)
		}
	}
	pr, pw, _ := os.Pipe()
	defer pw.Close()
	defer pr.Close()
	start := time.Now()
	var out bytes.Buffer
	if code := StopHook(pr, &out, state); code != 0 || strings.TrimSpace(out.String()) != "{}" || time.Since(start) > time.Second {
		t.Fatalf("stalled StopHook: code=%d out=%q elapsed=%v", code, out.String(), time.Since(start))
	}

	// None of the rejected guard calls consumed the eligible m-guard continuation.
	if got := callStop(good); got != stopContinue {
		t.Fatalf("guard rejections consumed eligible continuation: got %s", got)
	}

	// After CloseMailbox, a StopHook must return {}.
	if err := h.MailSignal(t.Context(), msg.Message{MessageID: "m-close"}, adapter.Delivery{Mode: msg.Immediate, Target: b, VerifiedSender: true, SenderPeer: true}); err != nil {
		t.Fatal(err)
	}
	h.CloseMailbox(b)
	if got := callStop(good); got != "{}" {
		t.Fatalf("StopHook after CloseMailbox returned %s", got)
	}
	_ = context.Canceled
	_ = filepath.Base
}
