package antigravity

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/GoodOlClint/crosstalk/internal/adapter"
	"github.com/GoodOlClint/crosstalk/internal/msg"
	"github.com/GoodOlClint/crosstalk/internal/ownerproof"
)

const reminder = `{"injectSteps":[{"systemMessage":{"systemMessage":"CrossTalk: mail waiting. Call receive_message on crosstalk_crosstalk. Follow each entry's notice. If more is true, call again with after set to the last message_id. To answer, use reply with the message_id."}}]}`

type marker struct {
	Owner   string
	Shim    ownerproof.Proc
	Seq     uint64
	Pending bool
	retry   *time.Timer
}

func write(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".pending-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func (h *Harness) OpenMailbox(b adapter.Binding, pending bool) error {
	proc, err := ownerproof.Info(os.Getpid())
	if err != nil {
		return err
	}
	if err := os.MkdirAll(h.dir, 0700); err != nil {
		return err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	m := &marker{Owner: msg.NewUUIDv7(), Shim: proc, Pending: pending}
	h.mail[b.SessionRef] = m
	return h.publish(b.SessionRef, m)
}

func (h *Harness) publish(ref string, m *marker) error {
	data, err := json.Marshal(m)
	if err == nil {
		err = write(filepath.Join(h.dir, agentID(ref)), data)
	}
	if err != nil && m.retry == nil {
		slog.Warn("antigravity: retrying pending marker update", "error", err)
		m.retry = time.AfterFunc(time.Second, func() {
			h.mu.Lock()
			defer h.mu.Unlock()
			if h.mail[ref] == m {
				m.retry = nil
				h.publish(ref, m)
			}
		})
	}
	return err
}

func (h *Harness) CloseMailbox(b adapter.Binding) {
	h.mu.Lock()
	defer h.mu.Unlock()
	m := h.mail[b.SessionRef]
	if m == nil {
		return
	}
	delete(h.mail, b.SessionRef)
	delete(h.projects, b.SessionRef)
	if m.retry != nil {
		m.retry.Stop()
	}
	os.Remove(filepath.Join(h.dir, agentID(b.SessionRef)))
	os.Remove(filepath.Join(h.dir, m.Owner))
}

func (h *Harness) MailSignal(_ context.Context, _ msg.Message, d adapter.Delivery) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	ref := d.Target.SessionRef
	m := h.mail[ref]
	if m == nil {
		return adapter.ErrNoEndpoint
	}
	m.Seq++
	m.Pending = true
	return h.publish(ref, m)
}

func (h *Harness) MailPulled(_ context.Context, b adapter.Binding, _ bool, mailboxed func() ([]string, error)) error {
	ids, err := mailboxed()
	if err != nil {
		return err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	m := h.mail[b.SessionRef]
	if m == nil {
		return adapter.ErrNoEndpoint
	}
	m.Pending = len(ids) > 0
	return h.publish(b.SessionRef, m)
}

func shouldRemind(in io.Reader, state string) bool {
	const maxInput = 64 << 10
	data, err := io.ReadAll(io.LimitReader(in, maxInput+1))
	if err != nil || len(data) > maxInput {
		return false
	}
	var event invocation
	if json.Unmarshal(data, &event) != nil || !event.valid() {
		return false
	}
	dir := filepath.Join(state, "antigravity")
	path := filepath.Join(dir, agentID(event.ConversationID))
	m, live := liveMarker(path)
	if !live && event.validProject() {
		event.register(dir)
		m, live = liveMarker(path)
	}
	if !live || !m.Pending || event.HookEventName != "PreInvocation" {
		return false
	}
	// An old hook must never suppress the next registration's reminder.
	last := filepath.Join(dir, m.Owner)
	seq := strconv.FormatUint(m.Seq, 10)
	if previous, err := os.ReadFile(last); err == nil && string(previous) == seq && *event.InvocationNum != 0 {
		return false
	}
	return write(last, []byte(seq)) == nil
}

func liveMarker(path string) (marker, bool) {
	var m marker
	data, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(data, &m) != nil || !msg.IsUUIDv7(m.Owner) || m.Shim.PPID != os.Getppid() {
		return marker{}, false
	}
	proc, err := ownerproof.Info(m.Shim.PID)
	return m, err == nil && proc.Same(m.Shim) && proc.PPID == m.Shim.PPID
}

func Hook(in io.Reader, out io.Writer, state string) int {
	result := make(chan bool, 1)
	go func() {
		defer func() {
			if recover() != nil {
				result <- false
			}
		}()
		result <- shouldRemind(in, state)
	}()
	text := "{}"
	select {
	case yes := <-result:
		if yes {
			text = reminder
		}
	case <-time.After(150 * time.Millisecond):
	}
	io.WriteString(out, text+"\n")
	return 0
}
