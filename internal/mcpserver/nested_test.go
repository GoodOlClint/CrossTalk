package mcpserver

import (
	"context"
	"testing"

	"github.com/GoodOlClint/crosstalk/internal/harness"
)

type nestedCaller struct{ harness.Harness }

func (n nestedCaller) Identify(ctx context.Context, req harness.RequestContext) (harness.Session, bool, error) {
	s, ok, err := n.Harness.Identify(ctx, req)
	s.Nested = req.Meta["nested"] == true
	return s, ok, err
}

func TestNestedBeforeRegistration(t *testing.T) {
	e := newEnv(t, 999999, NewFakeBackend())
	e.srv.harnesses[0] = nestedCaller{e.srv.harnesses[0]}
	child := thread("root")
	child["nested"] = true
	deny := func() {
		list := e.mustOK(child, "list_agents", map[string]any{})
		for _, row := range list["agents"].([]any) {
			if row.(map[string]any)["you"] == true {
				t.Fatal("nested session presented as the parent")
			}
		}
		for _, tool := range []string{"ask", "send_message"} {
			e.mustErr(child, tool, map[string]any{"to": "peer", "text": "x"}, CodeRejected, "nested")
		}
		for _, tool := range []string{"rename", "claim", "release"} {
			e.mustErr(child, tool, map[string]any{"name": "peer"}, CodeRejected, "nested")
		}
		for _, tool := range []string{"attach", "detach"} {
			e.mustErr(child, tool, map[string]any{"inbox": "team"}, CodeRejected, "nested")
		}
		e.mustErr(child, "grant", map[string]any{"inbox": "team", "to": "peer"}, CodeRejected, "nested")
		e.mustErr(child, "receive_message", map[string]any{}, CodeRejected, "nested")
		e.mustErr(child, "reply", map[string]any{"message_id": "m", "text": "x"}, CodeRejected, "nested")
	}
	deny()
	if ds, err := e.reg.List(); err != nil || len(ds) != 0 || len(e.fb.Calls()) != 0 {
		t.Fatalf("child registered: %v %v", ds, err)
	}
	e.mustOK(thread("root"), "receive_message", map[string]any{})
	deny()
}
