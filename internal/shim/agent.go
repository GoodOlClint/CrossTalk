package shim

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/GoodOlClint/crosstalk/internal/adapter"
	"github.com/GoodOlClint/crosstalk/internal/harness"
	"github.com/GoodOlClint/crosstalk/internal/journal"
	"github.com/GoodOlClint/crosstalk/internal/mcpserver"
	"github.com/GoodOlClint/crosstalk/internal/msg"
	"github.com/GoodOlClint/crosstalk/internal/prebind"
	"github.com/GoodOlClint/crosstalk/internal/receiver"
	"github.com/GoodOlClint/crosstalk/internal/registry"
)

var ErrSessionMismatch = errors.New("shim: harness session does not match the caller")

// AgentState is one bound agent's per-agent state in this process (§9):
// harness binding, receiver over its journal, uds ingress and A2A listener.
type AgentState struct {
	shim    *Shim
	agent   *mcpserver.Agent
	binding adapter.Binding
	harness harness.Harness
	udsPath string
	boundAt time.Time

	rcv *receiver.Receiver
	uds harness.Ingress
	a2a A2AListener

	ctx    context.Context
	cancel context.CancelFunc
	serve  chan struct{}

	replyMu sync.Mutex
	drainMu sync.Mutex

	mu       sync.Mutex
	up       bool
	closed   bool
	deadline map[string]*time.Timer
	sends    map[string]int
	retrying map[string]bool

	closeDone chan struct{}
	closeErr  error
}

func (st *AgentState) Agent() *mcpserver.Agent { return st.agent }

func (st *AgentState) boundTime() time.Time {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.boundAt
}
func (st *AgentState) Binding() adapter.Binding     { return st.binding }
func (st *AgentState) Receiver() *receiver.Receiver { return st.rcv }
func (st *AgentState) UDSPath() string              { return st.udsPath }

// Receive is the single entry into this agent's receiver chain for an
// ingress (the A2A server calls it).
func (st *AgentState) Receive(ctx context.Context, in receiver.Inbound) receiver.Result {
	return st.rcv.Receive(ctx, in)
}

func (st *AgentState) started() bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.up && !st.closed
}

// self is read per message: a claim changes role and owner (§7).
func (st *AgentState) self() receiver.Recipient {
	d := st.agent.Descriptor()
	r := receiver.Recipient{AgentID: st.agent.ID(), Name: st.agent.Name(), Role: d.Role, Binding: st.binding}
	if c, ok := st.agent.Journal().Latest(journal.Record{Type: journal.TypeClaim}); ok && c.Claimed {
		r.Owner = c.Owner
	}
	if r.Role == "" {
		r.Role = registry.RolePrimary
	}
	return r
}

func (s *Shim) state(a *mcpserver.Agent) (*AgentState, error) {
	s.mu.Lock()
	st := s.agents[a.ID()]
	s.mu.Unlock()
	if st == nil || !st.started() {
		return nil, &mcpserver.Error{Code: mcpserver.CodeNotReady, Reason: "agent_not_bound"}
	}
	return st, nil
}

// RefreshExport implements mcpserver.Refresher.
func (s *Shim) RefreshExport(a *mcpserver.Agent, h *mcpserver.AgentHandoff) {
	s.mu.Lock()
	st := s.agents[a.ID()]
	s.mu.Unlock()
	if st != nil && st.agent == a {
		st.mu.Lock()
		h.Binding, h.BoundAt = st.binding, st.boundAt
		st.mu.Unlock()
	}
}

// RefreshResume implements mcpserver.Refresher: the pre-bind hint for
// no_such_message keeps the time the session first bound, not the refresh.
func (s *Shim) RefreshResume(a *mcpserver.Agent, h mcpserver.AgentHandoff) {
	s.mu.Lock()
	st := s.agents[a.ID()]
	s.mu.Unlock()
	if st != nil && st.agent == a && !h.BoundAt.IsZero() {
		st.mu.Lock()
		st.boundAt = h.BoundAt
		st.mu.Unlock()
	}
}

// BindHarness confirms which conversation the agent is (§3 F2) through the
// harness that identified it.
func (s *Shim) BindHarness(ctx context.Context, a *mcpserver.Agent) (adapter.Binding, error) {
	st := &AgentState{shim: s, agent: a, udsPath: s.reg.UDSPath(a.ID()), deadline: map[string]*time.Timer{}, sends: map[string]int{}}
	h := harness.Lookup(s.opt.Harnesses, a.Harness())
	if h == nil {
		return adapter.Binding{}, fmt.Errorf("shim: unknown harness %q", a.Harness())
	}
	b, ok, err := h.Bind(ctx, a.Request())
	if errors.Is(err, harness.ErrAmbiguous) {
		s.log.Warn("shim: session reachable through several endpoints; inbound unreachable", "harness", a.Harness(), "session", a.SessionRef(), "err", err)
		err = nil
	}
	if err != nil {
		return adapter.Binding{}, err
	}
	if !ok {
		return adapter.Binding{}, fmt.Errorf("shim: harness %q does not claim the caller", a.Harness())
	}
	if b.SessionRef != a.SessionRef() {
		return adapter.Binding{}, fmt.Errorf("%w: %s != %s", ErrSessionMismatch, b.SessionRef, a.SessionRef())
	}
	st.harness = h
	st.binding = b
	st.boundAt = s.opt.Now()
	s.mu.Lock()
	if old := s.agents[a.ID()]; old != nil && old.started() {
		s.mu.Unlock()
		return adapter.Binding{}, &mcpserver.Error{Code: mcpserver.CodeRejected, Reason: "agent_held"}
	}
	s.agents[a.ID()] = st
	s.mu.Unlock()
	return b, nil
}

// Bind builds the receiver on the opened journal, recovers it, and binds the
// uds ingress and the A2A listener before mcpserver publishes the
// descriptor (§3 order).
func (s *Shim) Bind(ctx context.Context, a *mcpserver.Agent) (mcpserver.BindInfo, error) {
	s.mu.Lock()
	st := s.agents[a.ID()]
	s.mu.Unlock()
	if st == nil || st.agent != a {
		return mcpserver.BindInfo{}, errors.New("shim: Bind before BindHarness")
	}
	st.rcv = receiver.New(receiver.Config{
		Journal:     a.Journal(),
		Adapter:     st.injector(st.harness),
		MailboxFits: st.mailboxFit(),
		Self:        st.self,
		Now:         s.opt.Now,
	})
	if err := st.rcv.Recover(a.Replay()); err != nil {
		return mcpserver.BindInfo{}, err
	}
	if lifecycle, ok := st.harness.(harness.MailboxLifecycle); ok {
		pending, err := st.rcv.HasMail()
		if err != nil {
			return mcpserver.BindInfo{}, err
		}
		if err := lifecycle.OpenMailbox(st.binding, pending); err != nil {
			return mcpserver.BindInfo{}, err
		}
	}
	st.drainPreBind()
	st.ctx, st.cancel = context.WithCancel(s.ctx)
	var u harness.Ingress
	if s.ingress != nil {
		u = s.ingress.NewIngress(harness.IngressConfig{Path: st.udsPath, Directory: s.reg, Receiver: st.rcv, StartTime: s.reg.StartTime, PeerPID: s.udsPeerPID})
	}
	if u != nil {
		if err := u.Listen(); err != nil {
			return mcpserver.BindInfo{}, err
		}
		serve := make(chan struct{})
		st.mu.Lock()
		st.uds, st.serve = u, serve
		st.mu.Unlock()
		go func() {
			defer close(serve)
			if err := u.Serve(st.ctx); err != nil {
				s.log.Warn("shim: uds ingress stopped", "agent", a.ID(), "err", err)
			}
		}()
	}
	st.mu.Lock()
	st.up = true
	st.mu.Unlock()
	info := mcpserver.BindInfo{HarnessEndpoint: st.binding.HarnessEndpoint, HarnessVersion: st.binding.HarnessVersion}
	if s.opt.StartA2A != nil {
		l, err := s.opt.StartA2A(ctx, st)
		if err != nil {
			return mcpserver.BindInfo{}, err
		}
		st.mu.Lock()
		st.a2a = l
		st.mu.Unlock()
		info.A2AURL, info.CredentialRef = l.URL, l.CredentialRef
	}
	st.rearmDeadlines()
	return info, nil
}

// drainPreBind replays the informs delivered to this session before it bound
// into its journal. A failure is logged and leaves the claimed file for the
// next drain; it never fails a bind or a reply.
func (st *AgentState) drainPreBind() {
	st.drainMu.Lock()
	defer st.drainMu.Unlock()
	t := prebind.Target{AgentID: st.agent.ID(), Harness: string(st.binding.Harness), SessionRef: st.binding.SessionRef}
	err := st.shim.prebind.Drain(t, func(e prebind.Entry) error {
		var m msg.Message
		if json.Unmarshal([]byte(e.Message), &m) != nil {
			return nil
		}
		err := st.rcv.ImportDelivered(receiver.Delivered{Sender: e.Sender, Message: m, DeliveredAt: e.DeliveredAt, State: e.State})
		if errors.Is(err, receiver.ErrNotImportable) {
			return nil
		}
		return err
	})
	if err != nil {
		st.shim.log.Warn("shim: pre-bind drain", "agent", st.agent.ID(), "err", err)
	}
}

// Published starts replaying a's reply obligations; mcpserver calls it once
// a's descriptor is published.
func (s *Shim) Published(a *mcpserver.Agent) {
	s.mu.Lock()
	st := s.agents[a.ID()]
	s.mu.Unlock()
	if st != nil && st.agent == a && st.started() && a.Admit() {
		go func() {
			defer a.Done()
			st.retryObligations()
		}()
	}
}

// CloseAgent stops the agent's listeners and removes its socket while
// mcpserver still holds the agent lock (§9 Exit). The journal is kept.
func (s *Shim) CloseAgent(a *mcpserver.Agent) error {
	s.mu.Lock()
	st := s.agents[a.ID()]
	if st != nil && st.agent == a {
		delete(s.agents, a.ID())
	} else {
		st = nil
	}
	s.mu.Unlock()
	if st == nil {
		return nil
	}
	return s.closeState(st)
}

// HandlerCloseWait bounds how long closeState waits, in total, for the A2A
// listener and the UDS handlers to stop after their context is cancelled and
// for the agent's in-flight tool calls and background workers to finish.
var HandlerCloseWait = 5 * time.Second

func (s *Shim) closeState(st *AgentState) error {
	st.mu.Lock()
	if st.closed {
		done := st.closeDone
		st.mu.Unlock()
		<-done
		return st.closeErr
	}
	st.closed = true
	st.closeDone = make(chan struct{})
	defer close(st.closeDone)
	for _, t := range st.deadline {
		t.Stop()
	}
	st.mu.Unlock()
	if st.cancel != nil {
		st.cancel()
	}
	ctx, cancel := context.WithTimeout(context.Background(), HandlerCloseWait)
	defer cancel()
	a2aDone, udsDone, callsDone := make(chan error, 1), make(chan error, 1), make(chan error, 1)
	if st.agent != nil {
		go func() { callsDone <- st.agent.Drain(ctx) }()
	} else {
		callsDone <- nil
	}
	if st.a2a.Close != nil {
		go func() { a2aDone <- st.a2a.Close(ctx) }()
	} else {
		a2aDone <- nil
	}
	if st.uds != nil {
		go func() {
			err := st.uds.Close()
			<-st.serve
			udsDone <- err
		}()
	} else {
		udsDone <- nil
	}
	var errs []error
	timedOut := false
	for range 3 {
		select {
		case err := <-callsDone:
			timedOut = timedOut || errors.Is(err, context.DeadlineExceeded)
		case err := <-a2aDone:
			timedOut = timedOut || errors.Is(err, context.DeadlineExceeded)
			errs = append(errs, err)
		case err := <-udsDone:
			if err != nil && !errors.Is(err, net.ErrClosed) {
				errs = append(errs, err)
			}
		case <-ctx.Done():
			timedOut = true
		}
		if timedOut {
			break
		}
	}
	if timedOut {
		s.log.Warn("shim: handlers did not stop; keeping agent ownership", "uds", st.udsPath, "wait", HandlerCloseWait)
		st.closeErr = errors.Join(append(errs, fmt.Errorf("%w after %v", mcpserver.ErrCloseTimeout, HandlerCloseWait))...)
		return st.closeErr
	}
	if lifecycle, ok := st.harness.(harness.MailboxLifecycle); ok {
		lifecycle.CloseMailbox(st.binding)
	}
	if st.uds != nil {
		for _, p := range st.uds.Files() {
			if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}

// injector is h as this agent injects into it: Delivery.ReplyAddress is h's
// native reply address for this agent.
func (st *AgentState) injector(h harness.Harness) adapter.Adapter {
	return injector{Harness: h, reply: h.NativeReplyAddress(harness.Self{Binding: st.binding, UDSPath: st.udsPath})}
}

type injector struct {
	harness.Harness
	reply string
}

func (i injector) Inject(ctx context.Context, m msg.Message, d adapter.Delivery) (adapter.State, error) {
	d.ReplyAddress = i.reply
	return i.Harness.Inject(ctx, m, d)
}

// MailSignal forwards to the harness when it implements adapter.MailSignaler.
func (i injector) MailSignal(ctx context.Context, m msg.Message, d adapter.Delivery) error {
	ms, ok := i.Harness.(adapter.MailSignaler)
	if !ok {
		return nil
	}
	d.ReplyAddress = i.reply
	return ms.MailSignal(ctx, m, d)
}

// MailPulled forwards to the harness when it implements adapter.PullSignaler.
func (i injector) MailPulled(ctx context.Context, target adapter.Binding, more bool, mailboxed func() ([]string, error)) error {
	ps, ok := i.Harness.(adapter.PullSignaler)
	if !ok {
		return nil
	}
	return ps.MailPulled(ctx, target, more, mailboxed)
}

type pausable interface {
	Pause() error
	Unpause() error
}

// PauseIngress closes every agent's unix socket and A2A listener, so a peer
// dial fails as for a stopped agent (ADR 0030 quiesce); the returned func
// listens again at the same endpoints and reports the agents for which that
// failed. Work already admitted is counted by package quiesce, not here.
func (s *Shim) PauseIngress() (unpause func() (lost []*mcpserver.Agent)) {
	s.mu.Lock()
	sts := make([]*AgentState, 0, len(s.agents))
	for _, st := range s.agents {
		sts = append(sts, st)
	}
	s.mu.Unlock()
	type reopen struct {
		a *mcpserver.Agent
		f func() error
	}
	var undo []reopen
	for _, st := range sts {
		st.mu.Lock()
		if !st.up || st.closed {
			st.mu.Unlock()
			continue
		}
		uds, a2a := st.uds, st.a2a
		st.mu.Unlock()
		if p, ok := uds.(pausable); ok {
			if err := p.Pause(); err != nil {
				s.log.Warn("shim: pausing uds ingress", "agent", st.agent.ID(), "err", err)
			}
			undo = append(undo, reopen{st.agent, p.Unpause})
		}
		if a2a.Pause != nil {
			if err := a2a.Pause(); err != nil {
				s.log.Warn("shim: pausing a2a listener", "agent", st.agent.ID(), "err", err)
			}
			if a2a.Unpause != nil {
				undo = append(undo, reopen{st.agent, a2a.Unpause})
			}
		}
	}
	return func() (lost []*mcpserver.Agent) {
		for _, r := range undo {
			if err := r.f(); err != nil {
				s.log.Warn("shim: reopening ingress after a refresh gave up", "agent", r.a.ID(), "err", err)
				if !slices.Contains(lost, r.a) {
					lost = append(lost, r.a)
				}
			}
		}
		return lost
	}
}
