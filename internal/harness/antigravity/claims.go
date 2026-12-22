package antigravity

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/GoodOlClint/crosstalk/internal/harness"
	"github.com/GoodOlClint/crosstalk/internal/ownerproof"
	"github.com/GoodOlClint/crosstalk/internal/peercred"
	"github.com/GoodOlClint/crosstalk/internal/quiesce"
)

type invocation struct {
	HookEventName, ConversationID, RootConversationID, ArtifactDirectoryPath, Cwd string
	InvocationNum                                                                 *int
}

func (e invocation) valid() bool {
	return (e.HookEventName == "PreInvocation" || e.HookEventName == "PostInvocation") &&
		e.InvocationNum != nil && *e.InvocationNum >= 0 && e.ConversationID == e.RootConversationID &&
		valid(e.RootConversationID, e.ConversationID, e.ArtifactDirectoryPath)
}

func (e invocation) validProject() bool {
	return filepath.IsAbs(e.Cwd) && filepath.Clean(e.Cwd) == e.Cwd && !strings.ContainsRune(e.Cwd, 0)
}

func claimPath(dir string, parent int) string {
	return filepath.Join(dir, fmt.Sprintf("%d.sock", parent))
}

func sibling(c *net.UnixConn, parent int, args ...string) bool {
	pid, err := peercred.PeerPID(c)
	if err != nil || parent <= 1 || parent != os.Getppid() {
		return false
	}
	p, err := ownerproof.Info(pid)
	if err != nil || p.PPID != parent {
		return false
	}
	_, argv, err := ownerproof.Args(pid)
	if err != nil || len(argv) == 0 || !slices.Equal(argv[1:], args) {
		return false
	}
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	ok, err := ownerproof.ExecutableIs(pid, exe)
	return err == nil && ok
}

func (e invocation) register(dir string) {
	parent := os.Getppid()
	c, err := net.DialTimeout("unix", claimPath(dir, parent), 40*time.Millisecond)
	if err != nil {
		return
	}
	defer c.Close()
	if !sibling(c.(*net.UnixConn), parent, "mcp") {
		return
	}
	c.SetDeadline(time.Now().Add(120 * time.Millisecond))
	if json.NewEncoder(c).Encode(e) == nil {
		// Keep the hook alive for peer verification and give recovery a chance to publish.
		c.Read(make([]byte, 1))
	}
}

func listen(dir, path string) (*net.UnixListener, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	var st syscall.Stat_t
	if err := syscall.Lstat(dir, &st); err != nil || st.Mode&syscall.S_IFMT != syscall.S_IFDIR || st.Mode&0077 != 0 || int(st.Uid) != os.Geteuid() {
		return nil, errors.New("antigravity claim directory must be private")
	}
	// Serialize stale socket replacement across concurrent shim startups.
	d, err := os.Open(dir)
	if err != nil {
		return nil, err
	}
	defer d.Close()
	if err := syscall.Flock(int(d.Fd()), syscall.LOCK_EX); err != nil {
		return nil, err
	}
	if fi, err := os.Lstat(path); err == nil && fi.Mode()&os.ModeSocket != 0 {
		c, err := net.DialTimeout("unix", path, 50*time.Millisecond)
		if err == nil {
			c.Close()
			return nil, syscall.EADDRINUSE
		}
		if errors.Is(err, syscall.ECONNREFUSED) {
			if err := os.Remove(path); err != nil {
				return nil, err
			}
		}
	}
	return net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
}

func (h *Harness) ServeClaims(ctx context.Context, r harness.SessionRegistrar) error {
	parent := os.Getppid()
	if _, err := hostPath(parent); err != nil {
		return nil
	}
	ln, err := listen(h.dir, claimPath(h.dir, parent))
	if err != nil {
		return err
	}
	defer ln.Close()
	stop := context.AfterFunc(ctx, func() { ln.Close() })
	defer stop()
	for {
		c, err := ln.AcceptUnix()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		h.claim(ctx, c, parent, r)
		c.Close()
	}
}

func (h *Harness) claim(ctx context.Context, c *net.UnixConn, parent int, r harness.SessionRegistrar) {
	c.SetReadDeadline(time.Now().Add(120 * time.Millisecond))
	if !sibling(c, parent, "hook", "antigravity", "invocation") {
		return
	}
	var e invocation
	if json.NewDecoder(io.LimitReader(c, 8192)).Decode(&e) != nil || !e.valid() || !e.validProject() {
		return
	}
	done, ok := quiesce.Hold(ctx)
	if !ok {
		return
	}
	defer done()
	req := harness.RequestContext{
		ParentPID: parent, ClaimCwd: e.Cwd,
		Client: harness.ClientInfo{Name: "antigravity-client"},
		Meta:   map[string]any{prefix + "root_conversation_id": e.RootConversationID, prefix + "conversation_id": e.ConversationID, prefix + "artifacts_dir": e.ArtifactDirectoryPath},
	}
	if err := r.RegisterSession(ctx, req, e.Cwd); err != nil {
		slog.Warn("antigravity: registration failed", "error", err)
	}
}
