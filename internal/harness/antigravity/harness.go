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
	dir       string
	host      func(int) bool
	version   string
	mu        sync.Mutex
	mail      map[string]*marker
	projects  map[string]string
	artifacts map[string]string
}

func NewHarness(state string) *Harness {
	h := &Harness{dir: filepath.Join(state, "antigravity"), mail: make(map[string]*marker), projects: make(map[string]string), artifacts: make(map[string]string)}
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
		return fmt.Sprintf("Antigravity %s is untested, tested 1.6.6", v), nil
	}
	return "", nil
}

type hostMode int

const (
	hostModeUnknown hostMode = iota
	hostModeStandalone
	hostModeSharedServer
)

var (
	boolHostFlags = map[string]bool{
		"-c":                             true,
		"--continue":                     true,
		"--dangerously-skip-permissions": true,
		"--disable-slash-commands":       true,
		"--new-project":                  true,
		"--remote-control":               true,
		"--sandbox":                      true,
	}
	valueHostFlags = map[string]bool{
		"--add-dir":            true,
		"--agent":              true,
		"--conversation":       true,
		"--effort":             true,
		"--hub-port":           true,
		"--input-format":       true,
		"--json-schema":        true,
		"--log-file":           true,
		"--mode":               true,
		"--model":              true,
		"--output-format":      true,
		"-p":                   true,
		"--print":              true,
		"--prompt":             true,
		"-i":                   true,
		"--prompt-interactive": true,
		"--print-timeout":      true,
		"--project":            true,
		"-r":                   true,
		"--resume":             true,
		"--settings":           true,
	}
	disallowedHostFlags = map[string]bool{
		"--server":       true,
		"--hub":          true,
		"--remote-agent": true,
	}
)

func normalizeHostFlag(name string) string {
	if strings.HasPrefix(name, "-") && !strings.HasPrefix(name, "--") && len(name) > 2 {
		return "-" + name
	}
	return name
}

func classifyHostArgs(args []string) (hostMode, error) {
	if len(args) == 0 {
		return hostModeUnknown, errors.New("empty host argv")
	}
	sawNoServer := false
	for i := 1; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			return hostModeUnknown, errors.New("ambiguous host arguments")
		}
		if strings.HasPrefix(a, "-") && a != "-" {
			name, val, hasEq := strings.Cut(a, "=")
			name = normalizeHostFlag(name)
			if name == "--no-server" {
				if hasEq {
					return hostModeUnknown, errors.New("ambiguous host mode")
				}
				sawNoServer = true
				continue
			}
			if disallowedHostFlags[name] {
				return hostModeUnknown, errors.New("unsupported Antigravity host mode")
			}
			if boolHostFlags[name] {
				if hasEq && val != "true" && val != "false" {
					return hostModeUnknown, errors.New("ambiguous boolean flag")
				}
				continue
			}
			if valueHostFlags[name] {
				if !hasEq {
					if i+1 >= len(args) {
						return hostModeUnknown, errors.New("missing flag value")
					}
					i++
				}
				continue
			}
			return hostModeUnknown, errors.New("unknown Antigravity host flag")
		}
		// First positional token: only measured shared-server daemon forms are recognized.
		if a == "server" {
			if sawNoServer {
				return hostModeUnknown, errors.New("ambiguous host mode")
			}
			rest := args[i+1:]
			if len(rest) == 0 || (len(rest) == 1 && rest[0] == "run") {
				return hostModeSharedServer, nil
			}
			return hostModeUnknown, errors.New("unsupported Antigravity server subcommand")
		}
		return hostModeUnknown, errors.New("unsupported Antigravity subcommand")
	}
	return hostModeStandalone, nil
}

func hostModeAllowed(goos string, mode hostMode) bool {
	switch mode {
	case hostModeStandalone:
		return goos == "darwin" || goos == "linux"
	case hostModeSharedServer:
		return goos == "darwin"
	default:
		return false
	}
}

// IsSharedServerArgs reports whether args is an Antigravity shared CLI server
// daemon process (antigravity [global flags...] server [run]).
func IsSharedServerArgs(args []string) bool {
	if len(args) == 0 || filepath.Base(args[0]) != "antigravity" {
		return false
	}
	mode, err := classifyHostArgs(args)
	return err == nil && mode == hostModeSharedServer
}

func hostPath(pid int) (string, error) {
	exe, args, err := ownerproof.Args(pid)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(exe) || filepath.Base(exe) != "antigravity" {
		return "", errors.New("start Antigravity CLI (agy) on macOS or Linux")
	}
	mode, err := classifyHostArgs(args)
	if err != nil {
		return "", err
	}
	if !hostModeAllowed(runtime.GOOS, mode) {
		return "", errors.New("unsupported Antigravity host mode on " + runtime.GOOS)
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
	if root == current {
		h.artifacts[root] = path
		if r.ClaimCwd != "" {
			h.projects[root] = r.ClaimCwd
		}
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
