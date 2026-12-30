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

func TestClassifyHostArgs(t *testing.T) {
	cases := []struct {
		name    string
		args    []string
		want    hostMode
		wantErr bool
	}{
		{"plain standalone", []string{"/opt/bin/antigravity"}, hostModeStandalone, false},
		{"explicit no-server", []string{"/opt/bin/antigravity", "--no-server"}, hostModeStandalone, false},
		{"standalone with effort and model", []string{"/opt/bin/antigravity", "--effort", "low", "--model=flash"}, hostModeStandalone, false},
		{"standalone with bool -c", []string{"/opt/bin/antigravity", "-c"}, hostModeStandalone, false},
		{"standalone with --project server", []string{"/opt/bin/antigravity", "--project", "server"}, hostModeStandalone, false},
		{"standalone with --remote-control", []string{"/opt/bin/antigravity", "--remote-control"}, hostModeStandalone, false},
		{"standalone with prompt containing server run", []string{"/opt/bin/antigravity", "-p", "review server run"}, hostModeStandalone, false},
		{"standalone with --conversation", []string{"/opt/bin/antigravity", "--conversation", root}, hostModeStandalone, false},
		{"shared server bare", []string{"/opt/bin/antigravity", "server"}, hostModeSharedServer, false},
		{"shared server run", []string{"/opt/bin/antigravity", "server", "run"}, hostModeSharedServer, false},
		{"shared server with log-file=", []string{"/opt/bin/antigravity", "--log-file=/tmp/cli-server.log", "server", "run"}, hostModeSharedServer, false},
		{"shared server with log-file space", []string{"/opt/bin/antigravity", "--log-file", "/tmp/cli-server.log", "server", "run"}, hostModeSharedServer, false},
		{"bool -c does not swallow server", []string{"/opt/bin/antigravity", "-c", "server", "run"}, hostModeSharedServer, false},
		{"bool --remote-control does not swallow server", []string{"/opt/bin/antigravity", "--remote-control", "server", "run"}, hostModeSharedServer, false},
		{"reject empty argv", nil, hostModeUnknown, true},
		{"reject --no-server=false", []string{"/opt/bin/antigravity", "--no-server=false"}, hostModeUnknown, true},
		{"reject --no-server=true", []string{"/opt/bin/antigravity", "--no-server=true"}, hostModeUnknown, true},
		{"reject --server", []string{"/opt/bin/antigravity", "--server"}, hostModeUnknown, true},
		{"reject --no-server --server", []string{"/opt/bin/antigravity", "--no-server", "--server"}, hostModeUnknown, true},
		{"reject --no-server server run", []string{"/opt/bin/antigravity", "--no-server", "server", "run"}, hostModeUnknown, true},
		{"reject --hub", []string{"/opt/bin/antigravity", "--hub"}, hostModeUnknown, true},
		{"reject --hub=true", []string{"/opt/bin/antigravity", "--hub=true"}, hostModeUnknown, true},
		{"reject --remote-agent", []string{"/opt/bin/antigravity", "--remote-agent"}, hostModeUnknown, true},
		{"reject --remote-agent=true", []string{"/opt/bin/antigravity", "--remote-agent=true"}, hostModeUnknown, true},
		{"reject server status", []string{"/opt/bin/antigravity", "server", "status"}, hostModeUnknown, true},
		{"reject acp", []string{"/opt/bin/antigravity", "acp"}, hostModeUnknown, true},
		{"reject remote-control subcommand", []string{"/opt/bin/antigravity", "remote-control", "start"}, hostModeUnknown, true},
		{"reject missing flag value", []string{"/opt/bin/antigravity", "--model"}, hostModeUnknown, true},
		{"reject unknown flag", []string{"/opt/bin/antigravity", "--future-flag", "server"}, hostModeUnknown, true},
		{"reject double dash", []string{"/opt/bin/antigravity", "--", "server"}, hostModeUnknown, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := classifyHostArgs(tc.args)
			if (err != nil) != tc.wantErr || got != tc.want {
				t.Fatalf("classifyHostArgs(%q) = (%v, %v), want (%v, err=%v)", tc.args, got, err, tc.want, tc.wantErr)
			}
		})
	}
	if !IsSharedServerArgs([]string{"/opt/bin/antigravity", "--log-file=/tmp/x.log", "server", "run"}) {
		t.Fatal("expected IsSharedServerArgs true for server run")
	}
	if IsSharedServerArgs([]string{"/opt/bin/antigravity", "-p", "review server run"}) {
		t.Fatal("prompt containing server run misclassified as shared server")
	}
	if !hostModeAllowed("darwin", hostModeStandalone) || !hostModeAllowed("darwin", hostModeSharedServer) {
		t.Fatal("darwin should allow standalone and shared server")
	}
	if !hostModeAllowed("linux", hostModeStandalone) || hostModeAllowed("linux", hostModeSharedServer) {
		t.Fatal("linux should allow standalone only and reject shared server")
	}
	if hostModeAllowed("windows", hostModeStandalone) {
		t.Fatal("windows should not be allowed")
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
