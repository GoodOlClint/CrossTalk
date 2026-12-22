package shim

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/GoodOlClint/crosstalk/internal/adapter"
	"github.com/GoodOlClint/crosstalk/internal/msg"
)

type limitedMailbox struct{ *signalHarness }

func (limitedMailbox) MailboxBytes() int                            { return 7000 }
func (limitedMailbox) Notice(c msg.NoticeClass, from string) string { return msg.PeerNotice(c, from) }

func TestLimitedMailboxRoundTrip(t *testing.T) {
	w := newWorld(t)
	alice := w.claude(4001, "sess-alice", "alice")
	w.codex.addThread("T-bob", "bob")
	w.codex.SetDefaultInject(adapter.Outcome{State: adapter.Mailboxed})
	na := w.node(alice.pid, w.lb, nil)
	sh := &signalHarness{}
	nb := w.node(1, w.lb, func(o *Options) {
		for i, h := range o.Harnesses {
			if h.Name() == adapter.Codex {
				sh.Harness = h
				o.Harnesses[i] = limitedMailbox{sh}
			}
		}
	})
	pull := func(after string) map[string]any {
		t.Helper()
		out := nb.ok(thread("T-bob"), "receive_message", map[string]any{"after": after})
		data, err := json.Marshal(out)
		if err != nil || len(data) > 7000 {
			t.Fatalf("returned %d bytes, %v", len(data), err)
		}
		return out
	}
	pull("")
	for _, s := range []string{strings.Repeat("<", 1300), strings.Repeat("漢", 2400), strings.Repeat("x", 20480)} {
		out := na.ok(nil, "send_message", send("bob", s))
		if out["state"] != "rejected" || out["reason"] != "too_large" || out["hint"] == nil {
			t.Fatalf("oversize %v", out)
		}
	}
	if len(sh.signals) != 0 {
		t.Fatal(sh.signals)
	}
	text := strings.Repeat("<漢>\n", 220)
	var ids []string
	for range 2 {
		out := na.ok(nil, "send_message", send("bob", text))
		if out["state"] != "mailboxed" {
			t.Fatal(out)
		}
		ids = append(ids, out["message_id"].(string))
	}
	for _, again := range []bool{false, true} {
		for i, cursor := range []string{"", ids[0]} {
			page := pull(cursor)
			ms := page["messages"].([]any)
			if len(ms) != 1 || (page["more"] == true) != (i == 0) {
				t.Fatalf("entries %d more %v", len(ms), page["more"])
			}
			entry := ms[0].(map[string]any)
			if entry["message_id"] != ids[i] || entry["notice"] == nil || entry["text"] != text || (entry["possibly_seen"] == true) != again {
				t.Fatalf("bad entry %s", entry["message_id"])
			}
		}
	}
	if len(messageIDs(pull(""))) != 0 {
		t.Fatal("confirmed entry returned")
	}
}
