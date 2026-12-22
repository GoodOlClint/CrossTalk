package journal

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"
)

const DefaultRetention = 24 * time.Hour

// InformRouteTTL is how long a non-ask route stays open after its journaled
// open time (ADR 0010).
const InformRouteTTL = time.Hour

type Type string

const (
	TypeDedupe     Type = "dedupe"
	TypeTask       Type = "task"
	TypeDispatch   Type = "dispatch"
	TypeOutcome    Type = "outcome"
	TypeCancel     Type = "cancel"
	TypeRoute      Type = "route"
	TypeObligation Type = "obligation"
	TypeClaim      Type = "claim"
	TypeName       Type = "name"
	TypeOutbound   Type = "outbound"
	TypeReceipt    Type = "receipt"
	TypeNudge      Type = "nudge"
	TypeAttach     Type = "attach"
	TypeLeg        Type = "leg"
)

const (
	StateSubmitted   = "submitted"
	StateWorking     = "working"
	StateDispatching = "dispatching"
	StateUnknown     = "unknown"
	StateRecovered   = "recovered"
	StateCanceled    = "canceled"
	StateOpen        = "open"
	StateClosed      = "closed"
	StatePending     = "pending"
	StateDelivered   = "delivered"
	StateCompleted   = "completed"
	StateFailed      = "failed"
	StateRemoved     = "removed"
	StateRejected    = "rejected"
	StateUnreachable = "unreachable"
	// Inbound mailbox entry states, in rising rank (ADR 0028): a dedupe
	// record or outcome never moves to a lower rank once one is journaled.
	StateMailboxed = "mailboxed"
	StateConfirmed = "confirmed"
)

func mailRank(state string) int {
	switch state {
	case StateMailboxed:
		return 1
	case StateDelivered:
		return 2
	case StateConfirmed:
		return 3
	}
	return 0
}

type Binding struct {
	InstanceID      string `json:"instance_id"`
	HarnessEndpoint string `json:"harness_endpoint"`
	SessionRef      string `json:"session_ref"`
}

// SameConversation reports whether b and o name the same conversation on the
// same server; instance_id changes per registration and is not compared.
func (b Binding) SameConversation(o Binding) bool {
	return b.HarnessEndpoint == o.HarnessEndpoint && b.SessionRef == o.SessionRef
}

// Record is one journal line. Which fields are set depends on Type:
//
//	dedupe:     Sender, MessageID, State, Imported (set when the pre-bind store replayed the message), Inbox and Copy (a message that arrived through an inbox; Copy means a watcher's copy, which has no reply route)
//	task:       TaskID, MessageID, ContextID, Principal, Kind, State
//	            (submitted|working|completed|failed|canceled|removed), Delivery,
//	            Reason, Text (an ask's reply), Deadline, Message (appended history);
//	            a copy's task has Kind inform, OrigKind the kind it was sent as, Copy and Inbox
//	dispatch:   MessageID (State = dispatching), Sender (only for a remote sender's message: its host-scoped key)
//	outcome:    MessageID, State, Sender (as dispatch)
//	cancel:     MessageID, Sender (as dispatch)
//	route:      Session, MessageID, Sender (original sender), State open|closed
//	obligation: MessageID (the reply), InReplyTo, To, TaskID, State pending|completed|released|delivered, or closed (the ask closed first); the first carries Message
//	claim:      Owner (agent_id), Claimed
//	outbound:   MessageID, To (agent_id, harness:session_ref, or an unresolved name), Kind, State, Reason, TaskID (far side's), ContextID; the first carries Message, whose deadline_seconds and sent_at fix an ask's deadline
//	nudge:      To (the peer), Count (sends to it when the nudge fired); kept past retention, since it is the record of how often the nudge fires
//	attach:     Inbox, Attached (false once detached or dropped); At is the attached_at of the membership
//	leg:        MessageID, To (agent_id), Kind, State, Reason, TaskID; one inbox copy sent from this agent, kept apart from the outbound record that holds the responder leg
//	receipt:    MessageID (an admitted inbound reply), InReplyTo (the outbound ask it answers), Sender (the ask's peer agent_id), ContextID (the ask's)
type Record struct {
	Type      Type       `json:"type"`
	At        time.Time  `json:"at"`
	Binding   Binding    `json:"binding"`
	MessageID string     `json:"message_id,omitempty"`
	Sender    string     `json:"sender,omitempty"`
	State     string     `json:"state,omitempty"`
	TaskID    string     `json:"task_id,omitempty"`
	Principal string     `json:"principal,omitempty"`
	Kind      string     `json:"kind,omitempty"`
	Session   string     `json:"session,omitempty"`
	InReplyTo string     `json:"in_reply_to,omitempty"`
	To        string     `json:"to,omitempty"`
	Owner     string     `json:"owner,omitempty"`
	Claimed   bool       `json:"claimed,omitempty"`
	Name      string     `json:"name,omitempty"`
	ContextID string     `json:"context_id,omitempty"`
	Delivery  string     `json:"delivery,omitempty"`
	Reason    string     `json:"reason,omitempty"`
	Count     int        `json:"count,omitempty"`
	Text      string     `json:"text,omitempty"`
	Deadline  *time.Time `json:"deadline,omitempty"`
	Imported  bool       `json:"imported,omitempty"`
	Inbox     string     `json:"inbox,omitempty"`
	Copy      bool       `json:"copy,omitempty"`
	OrigKind  string     `json:"orig_kind,omitempty"`
	Attached  bool       `json:"attached,omitempty"`
	// Message is the normalized message a dedupe record was accepted with,
	// kept so the mailbox can return it; on a task record it is the A2A
	// message the change appended to the task's history.
	Message json.RawMessage `json:"message,omitempty"`
}

func (r Record) key() string {
	switch r.Type {
	case TypeDedupe:
		return "d\x00" + r.Sender + "\x00" + r.MessageID
	case TypeTask:
		return "t\x00" + r.TaskID
	case TypeDispatch, TypeOutcome, TypeCancel:
		return "m\x00" + r.dispatchKey()
	case TypeRoute:
		return "r\x00" + r.Session + "\x00" + r.MessageID + "\x00" + r.Sender
	case TypeObligation:
		return "o\x00" + r.MessageID
	case TypeClaim:
		return "c"
	case TypeName:
		return "u"
	case TypeOutbound:
		return "s\x00" + r.MessageID
	case TypeReceipt:
		return "p\x00" + r.InReplyTo + "\x00" + r.MessageID
	case TypeNudge:
		return "n\x00" + r.To + "\x00" + strconv.Itoa(r.Count)
	case TypeAttach:
		return "a\x00" + r.Inbox
	case TypeLeg:
		return "l\x00" + r.MessageID + "\x00" + r.To
	}
	return "?\x00" + string(r.Type)
}

// dispatchKey is the message_id alone for a local sender, so existing
// records keep their key, and the sender's scope plus message_id for a remote
// one.
func (r Record) dispatchKey() string { return dispatchKey(r.Sender, r.MessageID) }

func dispatchKey(scope, messageID string) string {
	if scope == "" {
		return messageID
	}
	return scope + "\x00" + messageID
}

type dispatchState struct {
	claimed  bool
	canceled bool
	outcome  string
}

// unresolved reports whether the latest record for a key keeps that key past retention.
func unresolved(latest Record) bool {
	switch latest.Type {
	case TypeDedupe, TypeTask:
		switch latest.State {
		case StateSubmitted, StateWorking, StateDispatching, StateUnknown, StateRecovered, StateMailboxed, StateDelivered:
			return true
		}
	case TypeDispatch:
		return true
	case TypeOutcome, TypeOutbound, TypeLeg:
		return latest.State == StateUnknown
	case TypeRoute:
		return latest.State == StateOpen
	case TypeObligation:
		switch latest.State {
		case StateDelivered, StateClosed, StateRejected, StateUnreachable:
			return false
		}
		return true
	case TypeClaim:
		return latest.Claimed
	case TypeName:
		return latest.Name != ""
	case TypeNudge:
		return true
	case TypeAttach:
		return latest.Attached
	}
	return false
}

// retained is unresolved, except that an open inform route past
// InformRouteTTL at now is treated as closed even before its close is journaled.
func retained(latest Record, now time.Time) bool {
	if latest.Type == TypeRoute && latest.State == StateOpen && latest.Kind != "" && latest.Kind != "ask" && now.Sub(latest.At) > InformRouteTTL {
		return false
	}
	return unresolved(latest)
}

// dependencies holds the message and task ids named by unresolved work; every
// record naming one of them is retained until that work resolves.
type dependencies struct {
	messages map[string]bool
	tasks    map[string]bool
}

// PrincipalCrossTalk is the dedupe sender of notices the shim injects into
// its own session, among them an ask's deadline expiry.
const PrincipalCrossTalk = "crosstalk"

// liveSet also keeps a handed-off outbound ask until a receipt record from its
// peer names it or an admitted expiry notice answers it: the asker has no
// local task record for it, and its deadline re-arm and receipt validation
// read this record. Reply bodies alone never settle it.
func liveSet(records []Record, latest map[string]Record, now time.Time) dependencies {
	d := dependencies{messages: map[string]bool{}, tasks: map[string]bool{}}
	answered := map[string]bool{}
	for _, r := range records {
		switch {
		case r.Type == TypeReceipt && r.InReplyTo != "":
			if o, ok := latest[Record{Type: TypeOutbound, MessageID: r.InReplyTo}.key()]; ok && o.To == r.Sender {
				answered[r.InReplyTo] = true
			}
		case r.Type == TypeDedupe && r.Sender == PrincipalCrossTalk && len(r.Message) > 0:
			if s := latest[r.key()].State; s != "accepted" && s != "queued" && mailRank(s) == 0 {
				continue
			}
			var m struct {
				InReplyTo *string `json:"in_reply_to"`
			}
			if json.Unmarshal(r.Message, &m) == nil && m.InReplyTo != nil {
				answered[*m.InReplyTo] = true
			}
		}
	}
	for _, l := range latest {
		if l.Type == TypeOutbound && l.Kind == "ask" && (l.State == "accepted" || l.State == "queued" || l.State == StateMailboxed) && !answered[l.MessageID] {
			d.messages[l.MessageID] = true
			continue
		}
		if !retained(l, now) {
			continue
		}
		for _, id := range []string{l.MessageID, l.InReplyTo} {
			if id != "" {
				d.messages[id] = true
			}
		}
		if l.TaskID != "" {
			d.tasks[l.TaskID] = true
		}
	}
	return d
}

func (d dependencies) holds(r Record) bool {
	return d.messages[r.MessageID] && r.MessageID != "" ||
		d.messages[r.InReplyTo] && r.InReplyTo != "" ||
		d.tasks[r.TaskID] && r.TaskID != ""
}

type Options struct {
	Now       func() time.Time
	Retention time.Duration
	// BeforeAppend, when set, runs before each append; a non-nil error fails
	// the append and writes nothing. Fault injection for tests.
	BeforeAppend func(Record) error
}

type Replay struct {
	// Dispatching holds claims with no recorded outcome. They are never
	// re-injected; the caller reconciles them against the harness.
	Dispatching []Record
	// Unresolved holds the latest record of every other unresolved key.
	Unresolved       []Record
	DiscardedPartial bool
	Truncated        int
}

type Journal struct {
	mu      sync.Mutex
	f       *os.File
	path    string
	binding Binding
	now     func() time.Time
	latest  map[string]Record
	// idSenders lists, per message_id, the sender keys holding a dedupe record.
	idSenders map[string]map[string]bool
	dispatch  map[string]*dispatchState
	// repairTo is the file size to truncate back to before the next append, or -1.
	repairTo     int64
	beforeAppend func(Record) error
}

var ErrClosed = errors.New("journal: closed")

func Path(stateDir, agentID string) string {
	return filepath.Join(stateDir, "journal", agentID+".jsonl")
}

// Open replays the agent's journal, drops a partial trailing line, truncates
// resolved records older than the retention window, and returns the journal
// ready for appends under binding. The caller must hold the agent lock.
func Open(stateDir, agentID string, binding Binding, opt Options) (*Journal, Replay, error) {
	if opt.Now == nil {
		opt.Now = time.Now
	}
	if opt.Retention == 0 {
		opt.Retention = DefaultRetention
	}
	path := Path(stateDir, agentID)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, Replay{}, err
	}
	records, partial, err := readAll(path)
	if err != nil {
		return nil, Replay{}, err
	}

	latest := map[string]Record{}
	for _, r := range records {
		latest[r.key()] = r
	}
	now := opt.Now()
	live := liveSet(records, latest, now)
	cutoff := now.Add(-opt.Retention)
	var kept []Record
	for _, r := range records {
		if !r.At.Before(cutoff) || retained(latest[r.key()], now) || live.holds(r) {
			kept = append(kept, r)
		}
	}
	rp := Replay{DiscardedPartial: partial, Truncated: len(records) - len(kept)}
	if partial || rp.Truncated > 0 {
		if err := rewrite(path, kept); err != nil {
			return nil, Replay{}, err
		}
	}

	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return nil, Replay{}, err
	}
	j := &Journal{f: f, path: path, binding: binding, now: opt.Now, latest: map[string]Record{}, idSenders: map[string]map[string]bool{}, dispatch: map[string]*dispatchState{}, repairTo: -1, beforeAppend: opt.BeforeAppend}
	for _, r := range kept {
		j.index(r)
	}
	for _, r := range j.latest {
		if !unresolved(r) {
			continue
		}
		if r.Type == TypeDispatch {
			rp.Dispatching = append(rp.Dispatching, r)
		} else {
			rp.Unresolved = append(rp.Unresolved, r)
		}
	}
	return j, rp, nil
}

// MaxRecordBytes bounds one serialized record, the longest line readAll scans.
const MaxRecordBytes = 16 << 20

var ErrRecordTooLarge = errors.New("journal: record exceeds the line limit")

func readAll(path string) ([]Record, bool, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	partial := false
	if n := len(b); n > 0 && b[n-1] != '\n' {
		partial = true
		b = b[:bytes.LastIndexByte(b, '\n')+1]
	}
	var out []Record
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 0, 64*1024), MaxRecordBytes)
	for line := 1; sc.Scan(); line++ {
		if len(sc.Bytes()) == 0 {
			continue
		}
		var r Record
		if err := json.Unmarshal(sc.Bytes(), &r); err != nil {
			return nil, false, fmt.Errorf("journal: %s line %d: %w", path, line, err)
		}
		out = append(out, r)
	}
	return out, partial, sc.Err()
}

func rewrite(path string, records []Record) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	w := bufio.NewWriter(tmp)
	for _, r := range records {
		line, err := json.Marshal(r)
		if err != nil {
			tmp.Close()
			return err
		}
		w.Write(line)
		w.WriteByte('\n')
	}
	if err := errors.Join(w.Flush(), tmp.Chmod(0o600), tmp.Sync(), tmp.Close()); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return err
	}
	return syncDir(filepath.Dir(path))
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(d.Sync(), d.Close())
}

func (j *Journal) index(r Record) {
	j.latest[r.key()] = r
	if r.MessageID == "" {
		return
	}
	if r.Type == TypeDedupe {
		if j.idSenders[r.MessageID] == nil {
			j.idSenders[r.MessageID] = map[string]bool{}
		}
		j.idSenders[r.MessageID][r.Sender] = true
	}
	switch r.Type {
	case TypeDispatch, TypeOutcome, TypeCancel:
	default:
		return
	}
	ds := j.dispatch[r.dispatchKey()]
	if ds == nil {
		ds = &dispatchState{}
		j.dispatch[r.dispatchKey()] = ds
	}
	switch r.Type {
	case TypeDispatch:
		ds.claimed = true
	case TypeOutcome:
		ds.outcome = r.State
	case TypeCancel:
		ds.canceled = true
	}
}

// appendLocked writes r, fsyncs, then indexes it; nothing is indexed if the write fails.
func (j *Journal) appendLocked(r Record) (Record, error) {
	if j.f == nil {
		return Record{}, ErrClosed
	}
	if cur, ok := j.regressed(r); ok {
		return cur, nil
	}
	if j.beforeAppend != nil {
		if err := j.beforeAppend(r); err != nil {
			return Record{}, err
		}
	}
	if r.At.IsZero() {
		r.At = j.now().UTC()
	}
	if r.Binding == (Binding{}) {
		r.Binding = j.binding
	}
	line, err := json.Marshal(r)
	if err != nil {
		return Record{}, err
	}
	if len(line) >= MaxRecordBytes {
		return Record{}, fmt.Errorf("%w: %d bytes, limit %d", ErrRecordTooLarge, len(line), MaxRecordBytes)
	}
	line = append(line, '\n')
	if j.repairTo >= 0 {
		if err := j.f.Truncate(j.repairTo); err != nil {
			return Record{}, fmt.Errorf("journal: unrepaired partial write: %w", err)
		}
		j.repairTo = -1
	}
	st, err := j.f.Stat()
	if err != nil {
		return Record{}, err
	}
	size := st.Size()
	_, err = j.f.Write(line)
	if err == nil {
		err = j.f.Sync()
	}
	if err != nil {
		if terr := j.f.Truncate(size); terr != nil {
			j.repairTo = size
			return Record{}, errors.Join(err, terr)
		}
		return Record{}, err
	}
	j.index(r)
	return r, nil
}

// regressed reports whether r would move a mailbox entry to a state of equal
// or lower rank than its journaled one; such a record is dropped. An outcome
// is compared against the dedupe record of its message_id, which has one sender.
func (j *Journal) regressed(r Record) (Record, bool) {
	switch r.Type {
	case TypeDedupe:
		if cur, ok := j.latest[r.key()]; ok && mailRank(cur.State) > 0 && mailRank(r.State) <= mailRank(cur.State) {
			return cur, true
		}
	case TypeOutcome:
		for s := range j.idSenders[r.MessageID] {
			if cur, ok := j.latest[Record{Type: TypeDedupe, Sender: s, MessageID: r.MessageID}.key()]; ok && mailRank(cur.State) > 0 && mailRank(r.State) < mailRank(cur.State) {
				return cur, true
			}
		}
	}
	return Record{}, false
}

func (j *Journal) Binding() Binding { return j.binding }

// Append durably records r. At and Binding default to now and the journal's binding.
func (j *Journal) Append(r Record) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	_, err := j.appendLocked(r)
	return err
}

// Accept records (sender, messageID) with state unless it is already recorded,
// in which case it returns the prior state and dup = true and writes nothing.
func (j *Journal) Accept(sender, messageID, state string) (prior string, dup bool, err error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if r, ok := j.latest[Record{Type: TypeDedupe, Sender: sender, MessageID: messageID}.key()]; ok {
		return r.State, true, nil
	}
	_, err = j.appendLocked(Record{Type: TypeDedupe, Sender: sender, MessageID: messageID, State: state})
	return state, false, err
}

// SetDedupeState records a later state for an accepted (sender, messageID).
func (j *Journal) SetDedupeState(sender, messageID, state string) error {
	return j.Append(Record{Type: TypeDedupe, Sender: sender, MessageID: messageID, State: state})
}

func (j *Journal) Dedupe(sender, messageID string) (string, bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	r, ok := j.latest[Record{Type: TypeDedupe, Sender: sender, MessageID: messageID}.key()]
	return r.State, ok
}

// Claim durably records a dispatch claim for messageID. It returns false, and
// writes nothing, if the message is already claimed or canceled. The claim is
// on disk before Claim returns, so a harness write may follow it.
func (j *Journal) Claim(messageID string) (bool, error) { return j.ClaimFor("", messageID) }

// ClaimFor is Claim in a sender's namespace: scope is "" for a local sender
// and the host-scoped key for a remote one, so two senders' equal message_ids
// are separate claims.
func (j *Journal) ClaimFor(scope, messageID string) (bool, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if ds := j.dispatch[dispatchKey(scope, messageID)]; ds != nil && (ds.claimed || ds.canceled) {
		return false, nil
	}
	if _, err := j.appendLocked(Record{Type: TypeDispatch, MessageID: messageID, Sender: scope, State: StateDispatching}); err != nil {
		return false, err
	}
	return true, nil
}

// Cancel durably records a cancel for messageID. It returns false, and writes
// nothing, if the message is already claimed or canceled.
func (j *Journal) Cancel(messageID string) (bool, error) { return j.CancelFor("", messageID) }

func (j *Journal) CancelFor(scope, messageID string) (bool, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if ds := j.dispatch[dispatchKey(scope, messageID)]; ds != nil && (ds.claimed || ds.canceled) {
		return false, nil
	}
	if _, err := j.appendLocked(Record{Type: TypeCancel, MessageID: messageID, Sender: scope, State: StateCanceled}); err != nil {
		return false, err
	}
	return true, nil
}

// Resolve records the dispatch outcome for a claimed messageID.
func (j *Journal) Resolve(messageID, state string) error { return j.ResolveFor("", messageID, state) }

func (j *Journal) ResolveFor(scope, messageID, state string) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	ds := j.dispatch[dispatchKey(scope, messageID)]
	if ds == nil || !ds.claimed {
		return fmt.Errorf("journal: resolve %s: not claimed", messageID)
	}
	_, err := j.appendLocked(Record{Type: TypeOutcome, MessageID: messageID, Sender: scope, State: state})
	return err
}

// DispatchState returns the latest dispatch-related record for messageID.
func (j *Journal) DispatchState(messageID string) (Record, bool) {
	return j.DispatchStateFor("", messageID)
}

func (j *Journal) DispatchStateFor(scope, messageID string) (Record, bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	r, ok := j.latest[Record{Type: TypeDispatch, MessageID: messageID, Sender: scope}.key()]
	return r, ok
}

// Latest returns the latest record sharing r's key.
func (j *Journal) Latest(r Record) (Record, bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	l, ok := j.latest[r.key()]
	return l, ok
}

func (j *Journal) Close() error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.f == nil {
		return nil
	}
	err := j.f.Close()
	j.f = nil
	return err
}

// PinnedName is the name the agent last set with rename, or "". It reads the
// file without the agent lock; a partial trailing line is ignored.
func PinnedName(stateDir, agentID string) string {
	rs, _, err := readAll(Path(stateDir, agentID))
	if err != nil {
		return ""
	}
	for i := len(rs) - 1; i >= 0; i-- {
		if rs[i].Type == TypeName && rs[i].Name != "" {
			return rs[i].Name
		}
	}
	return ""
}
