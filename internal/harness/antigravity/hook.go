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

const stopContinue = `{"decision":"continue","reason":"CrossTalk: mail waiting. Call receive_message on crosstalk_crosstalk. Follow each entry's notice. If more is true, call again with after set to the last message_id. To answer, use reply with the message_id."}`

type marker struct {
	Owner              string
	Shim               ownerproof.Proc
	Seq                uint64
	Pending            bool
	eligible           map[string]struct{}
	continueSeq        uint64
	claimedContinueSeq uint64
	wakeIDs            map[string]struct{}
	wakeSeq            uint64
	wakeAckSeq         uint64
	wakeRetry          *time.Timer
	wakeBackoff        time.Duration
	retry              *time.Timer
}

func stopEligible(m msg.Message, d adapter.Delivery) bool {
	return m.MessageID != "" &&
		d.Mode == msg.Immediate &&
		d.VerifiedSender &&
		d.SenderPeer &&
		!d.Replayed &&
		d.Inbox == "" &&
		!d.InboxCopy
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
	m := &marker{Owner: msg.NewUUIDv7(), Shim: proc, Pending: pending, eligible: make(map[string]struct{}), wakeIDs: make(map[string]struct{})}
	h.mail[b.SessionRef] = m
	h.publishWake(b.SessionRef, m)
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
	delete(h.artifacts, b.SessionRef)
	if m.retry != nil {
		m.retry.Stop()
	}
	if m.wakeRetry != nil {
		m.wakeRetry.Stop()
	}
	os.Remove(filepath.Join(h.dir, agentID(b.SessionRef)))
	os.Remove(filepath.Join(h.dir, m.Owner))
}

func (h *Harness) MailSignal(_ context.Context, m msg.Message, d adapter.Delivery) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	ref := d.Target.SessionRef
	mk := h.mail[ref]
	if mk == nil {
		return adapter.ErrNoEndpoint
	}
	mk.Seq++
	mk.Pending = true
	if stopEligible(m, d) {
		if mk.eligible == nil {
			mk.eligible = make(map[string]struct{})
		}
		mk.eligible[m.MessageID] = struct{}{}
		mk.continueSeq++
	}
	if wakeEligible(m, d) {
		if mk.wakeIDs == nil {
			mk.wakeIDs = make(map[string]struct{})
		}
		mk.wakeIDs[m.MessageID] = struct{}{}
		mk.wakeSeq++
		mk.wakeBackoff = 0
		h.publishWake(ref, mk)
	}
	return h.publish(ref, mk)
}

func (h *Harness) MailPulled(_ context.Context, b adapter.Binding, _ bool, mailboxed func() ([]string, error)) error {
	ids, err := mailboxed()
	if err != nil {
		return err
	}
	remaining := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		remaining[id] = struct{}{}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	mk := h.mail[b.SessionRef]
	if mk == nil {
		return adapter.ErrNoEndpoint
	}
	mk.Pending = len(ids) > 0
	for id := range mk.eligible {
		if _, ok := remaining[id]; !ok {
			delete(mk.eligible, id)
		}
	}
	for id := range mk.wakeIDs {
		if _, ok := remaining[id]; !ok {
			delete(mk.wakeIDs, id)
		}
	}
	if len(mk.wakeIDs) == 0 && mk.wakeAckSeq < mk.wakeSeq {
		mk.wakeAckSeq = mk.wakeSeq
		mk.wakeBackoff = 0
		h.publishWake(b.SessionRef, mk)
	}
	return h.publish(b.SessionRef, mk)
}

func (h *Harness) claimStop(e stopEvent) bool {
	if !e.valid() {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	mk := h.mail[e.ConversationID]
	if mk == nil || len(mk.eligible) == 0 || mk.continueSeq <= mk.claimedContinueSeq {
		return false
	}
	if e.WaiterOwner == mk.Owner && mk.wakeSeq > 0 && e.WaiterLastWoken >= mk.wakeSeq && !hasStopOnlyEligible(mk) {
		mk.claimedContinueSeq = mk.continueSeq
		return false
	}
	mk.claimedContinueSeq = mk.continueSeq
	if mk.wakeAckSeq < mk.wakeSeq {
		mk.wakeAckSeq = mk.wakeSeq
		mk.wakeBackoff = 0
		h.publishWake(e.ConversationID, mk)
	}
	// Advance PreInvocation debounce so the immediately following
	// PreInvocation(invocationNum: N+1) does not emit a duplicate reminder on
	// top of Stop's reason.
	_ = write(filepath.Join(h.dir, mk.Owner), []byte(strconv.FormatUint(mk.Seq, 10)))
	return true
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

func shouldContinue(in io.Reader, state string) bool {
	const maxInput = 64 << 10
	data, err := io.ReadAll(io.LimitReader(in, maxInput+1))
	if err != nil || len(data) > maxInput {
		return false
	}
	var event stopEvent
	if json.Unmarshal(data, &event) != nil || !event.valid() {
		return false
	}
	if st, ok := readWaitState(event.ArtifactDirectoryPath); ok {
		event.WaiterOwner = st.Owner
		event.WaiterLastWoken = st.LastWoken
	}
	return event.requestContinue(filepath.Join(state, "antigravity"))
}

func StopHook(in io.Reader, out io.Writer, state string) int {
	result := make(chan bool, 1)
	go func() {
		defer func() {
			if recover() != nil {
				result <- false
			}
		}()
		result <- shouldContinue(in, state)
	}()
	text := "{}"
	select {
	case yes := <-result:
		if yes {
			text = stopContinue
		}
	case <-time.After(150 * time.Millisecond):
	}
	io.WriteString(out, text+"\n")
	return 0
}
