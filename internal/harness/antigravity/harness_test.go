package antigravity

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/GoodOlClint/crosstalk/internal/adapter"
	"github.com/GoodOlClint/crosstalk/internal/harness"
	"github.com/GoodOlClint/crosstalk/internal/msg"
)

const root = "11111111-1111-4111-8111-111111111111"
const child = "22222222-2222-4222-8222-222222222222"
const brain = "/example/.gemini/antigravity-cli/brain/"

func TestIdentity(t *testing.T) {
	h := NewHarness(t.TempDir())
	h.host = func(int) bool { return true }
	for _, tt := range []struct {
		r, c, path string
		ok, nested bool
	}{
		{root, root, brain + root, true, false}, {root, child, brain + child, true, true},
		{root, child, brain + root, false, false}, {root, "", brain + root, false, false},
		{"", child, brain + child, false, false}, {"bad", "bad", brain + "bad", false, false},
		{root, root, "/antigravity-ide/brain/" + root, false, false},
		{root, root, "/fake-antigravity-cli/brain/" + root, false, false},
		{root, root, "/../antigravity-cli/brain/" + root, false, false},
	} {
		s, ok, err := h.Identify(t.Context(), harness.RequestContext{ParentPID: os.Getppid(), Client: harness.ClientInfo{Name: "antigravity-client"}, Meta: map[string]any{prefix + "root_conversation_id": tt.r, prefix + "conversation_id": tt.c, prefix + "artifacts_dir": tt.path}})
		if err != nil || ok != tt.ok || s.Nested != tt.nested || ok && s.SessionRef != root {
			t.Errorf("%+v => %+v %v %v", tt, s, ok, err)
		}
	}
	for _, v := range []string{"2.0.0", "1.6", "foo", "1.6.2-dev"} {
		if _, err := checkVersion(v); err == nil {
			t.Fatal(v)
		}
	}
	if warn, err := checkVersion("1.7.0"); err != nil || warn == "" {
		t.Fatal(warn, err)
	}
}

func TestReminder(t *testing.T) {
	dir := t.TempDir()
	h := NewHarness(dir)
	b := adapter.Binding{SessionRef: root, HarnessPID: os.Getppid(), Harness: adapter.Antigravity}
	run := func(id string, n int, want bool) {
		t.Helper()
		payload, _ := json.Marshal(map[string]any{"hookEventName": "PreInvocation", "rootConversationId": root, "conversationId": id, "artifactDirectoryPath": brain + id, "invocationNum": n, "lastUserInput": "private"})
		var out bytes.Buffer
		Hook(bytes.NewReader(payload), &out, dir)
		got := strings.TrimSpace(out.String())
		if want && got != reminder || !want && got != "{}" {
			t.Fatalf("%s %d => %s", id, n, got)
		}
	}
	if err := h.OpenMailbox(b, true); err != nil {
		t.Fatal(err)
	}
	defer h.CloseMailbox(b)
	run(child, 0, false)
	m := h.mail[root]
	proc := m.Shim
	m.Shim.Start = m.Shim.Start.Add(time.Second)
	if err := h.publish(root, m); err != nil {
		t.Fatal(err)
	}
	run(root, 0, false)
	m.Shim = proc
	if err := h.publish(root, m); err != nil {
		t.Fatal(err)
	}
	run(root, 1, true)
	run(root, 2, false)
	run(root, 0, true)
	if err := h.MailSignal(t.Context(), msg.Message{}, adapter.Delivery{Target: b}); err != nil {
		t.Fatal(err)
	}
	run(root, 2, true)
	if err := h.MailPulled(context.Background(), b, true, func() ([]string, error) { return nil, nil }); err != nil {
		t.Fatal(err)
	}
	run(root, 0, false)
	h.CloseMailbox(b)
	run(root, 0, false)
	if err := h.OpenMailbox(b, true); err != nil {
		t.Fatal(err)
	}
	run(root, 2, true)
	r, w, _ := os.Pipe()
	defer w.Close()
	defer r.Close()
	start := time.Now()
	var out bytes.Buffer
	Hook(r, &out, dir)
	if time.Since(start) > time.Second || strings.TrimSpace(out.String()) != "{}" {
		t.Fatal("blocked hook", out.String())
	}
}

func TestHookInvalidInput(t *testing.T) {
	for _, s := range []string{"{", "{}", strings.Repeat("a", 65537)} {
		var out bytes.Buffer
		if Hook(strings.NewReader(s), &out, t.TempDir()) != 0 || strings.TrimSpace(out.String()) != "{}" {
			t.Fatalf("invalid input: %q", out.String())
		}
	}
}
