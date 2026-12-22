// Package antigravity serves standalone Antigravity CLI conversations.
package antigravity

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/GoodOlClint/crosstalk/internal/adapter"
	"github.com/GoodOlClint/crosstalk/internal/harness"
	"github.com/GoodOlClint/crosstalk/internal/identity"
	"github.com/GoodOlClint/crosstalk/internal/msg"
	"github.com/GoodOlClint/crosstalk/internal/ownerproof"
	"github.com/GoodOlClint/crosstalk/internal/registry"
	"github.com/google/uuid"
)

const prefix = "antigravity.google/"

type Harness struct {
	dir      string
	host     func(int) bool
	version  string
	mu       sync.Mutex
	mail     map[string]*marker
	projects map[string]string
}

func NewHarness(state string) *Harness {
	h := &Harness{dir: filepath.Join(state, "antigravity"), mail: make(map[string]*marker), projects: make(map[string]string)}
	h.host = func(pid int) bool {
		if pid <= 1 || pid != os.Getppid() {
			return false
		}
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.version != "" {
			return true
		}
		v, err := standalone(pid)
		if err != nil {
			slog.Warn("antigravity: cannot verify standalone session", "error", err)
			return false
		}
		h.version = v
		return true
	}
	return h
}

var versionSyntax = regexp.MustCompile(`^1\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)

func checkVersion(v string) (string, error) {
	if !versionSyntax.MatchString(v) {
		return "", errors.New("expected Antigravity CLI 1.x.y")
	}
	if !strings.HasPrefix(v, "1.6.") {
		return fmt.Sprintf("Antigravity %s is untested, tested 1.6.2", v), nil
	}
	return "", nil
}

func hostPath(pid int) (string, error) {
	exe, args, err := ownerproof.Args(pid)
	if err != nil {
		return "", err
	}
	if runtime.GOOS != "darwin" || len(args) < 2 || args[1] != "--no-server" || !filepath.IsAbs(exe) || filepath.Base(exe) != "antigravity" {
		return "", errors.New("start with agy --no-server on macOS")
	}
	for _, arg := range args[2:] {
		if arg == "--server" || strings.HasPrefix(arg, "--server=") || strings.HasPrefix(arg, "--no-server=") {
			return "", errors.New("ambiguous host mode")
		}
	}
	if ok, err := ownerproof.ExecutableIs(pid, exe); err != nil || !ok {
		return "", errors.New("host executable changed")
	}
	return exe, nil
}

func standalone(pid int) (string, error) {
	exe, err := hostPath(pid)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, exe, "--version").Output()
	if err != nil {
		return "", err
	}
	v := strings.TrimSpace(string(out))
	warn, err := checkVersion(v)
	if warn != "" {
		slog.Warn(warn)
	}
	return v, err
}

func validID(id string) bool {
	u, err := uuid.Parse(id)
	return err == nil && u.Version() == 4 && u.Variant() == uuid.RFC4122 && u.String() == id
}

func valid(root, current, path string) bool {
	return validID(root) && validID(current) && filepath.IsAbs(path) && filepath.Clean(path) == path && strings.HasSuffix(path, "/antigravity-cli/brain/"+current)
}

func (*Harness) Name() adapter.Harness                        { return adapter.Antigravity }
func (*Harness) MailboxBytes() int                            { return 7000 }
func (*Harness) Notice(c msg.NoticeClass, from string) string { return msg.PeerNotice(c, from) }
func (*Harness) NativeReplyAddress(harness.Self) string       { return "" }
func (*Harness) Render(msg.Message, harness.Identity) any     { return nil }

func (h *Harness) Identify(_ context.Context, r harness.RequestContext) (harness.Session, bool, error) {
	root, _ := r.Meta[prefix+"root_conversation_id"].(string)
	current, _ := r.Meta[prefix+"conversation_id"].(string)
	path, _ := r.Meta[prefix+"artifacts_dir"].(string)
	if r.Client.Name != "antigravity-client" || !valid(root, current, path) || !h.host(r.ParentPID) {
		return harness.Session{}, false, nil
	}
	h.mu.Lock()
	if r.ClaimCwd != "" {
		h.projects[root] = r.ClaimCwd
	}
	cwd := h.projects[root]
	h.mu.Unlock()
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	name := os.Getenv("CROSSTALK_NAME")
	if name == "" {
		name = identity.FallbackName(string(h.Name()), cwd, agentID(root), func(string) bool { return false })
	}
	return harness.Session{Harness: h.Name(), SessionRef: root, Nested: root != current, Name: name, Cwd: cwd, HarnessPID: r.ParentPID}, true, nil
}

func (h *Harness) Bind(ctx context.Context, r harness.RequestContext) (adapter.Binding, bool, error) {
	s, ok, err := h.Identify(ctx, r)
	if !ok {
		return adapter.Binding{}, false, err
	}
	return adapter.Binding{Harness: h.Name(), HarnessVersion: h.version, HarnessPID: s.HarnessPID, SessionRef: s.SessionRef}, true, nil
}

func (h *Harness) Discover(context.Context) ([]harness.Session, error) {
	ds, err := registry.New(filepath.Dir(h.dir)).List()
	var sessions []harness.Session
	for _, d := range ds {
		if d.Harness != string(h.Name()) || d.HarnessPID == nil || d.HarnessStartedAt == nil {
			continue
		}
		p, err := ownerproof.Info(*d.HarnessPID)
		if err != nil || !p.Start.Equal(*d.HarnessStartedAt) {
			continue
		}
		sessions = append(sessions, harness.Session{Harness: h.Name(), SessionRef: d.SessionRef, Name: d.Name, Cwd: d.Cwd, HarnessPID: p.PID, Reachable: true, DeliveryMode: "mailbox"})
	}
	return sessions, err
}

func (*Harness) Register(context.Context, string) (adapter.Binding, error) {
	return adapter.Binding{}, adapter.ErrNoEndpoint
}
func (h *Harness) Status(_ context.Context, ref string) (adapter.SessionStatus, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	ok := h.mail[ref] != nil
	return adapter.SessionStatus{Loaded: ok, Reachable: ok}, nil
}

func (h *Harness) Inject(ctx context.Context, _ msg.Message, d adapter.Delivery) (adapter.State, error) {
	s, _ := h.Status(ctx, d.Target.SessionRef)
	if d.Target.Harness != h.Name() || !s.Reachable {
		return adapter.Unreachable, adapter.ErrNoEndpoint
	}
	return adapter.Mailboxed, nil
}

func agentID(root string) string { return identity.AgentID(string(adapter.Antigravity), root) }
