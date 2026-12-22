package antigravity

import (
	"errors"
	"io"
	"os"
	"syscall"
	"testing"
	"time"
)

func TestClaimSocket(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "agysock")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path := claimPath(dir, os.Getppid())
	ln, err := listen(dir, path)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	ln.SetDeadline(time.Now().Add(2 * time.Second))
	zero := 0
	e := invocation{"PreInvocation", root, root, brain + root, "/project", &zero}
	go e.register(dir)
	c, err := ln.AcceptUnix()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetReadDeadline(time.Now().Add(time.Second))
	if b, err := io.ReadAll(c); err != nil || len(b) != 0 {
		t.Fatal("unverified server received a claim", err)
	}
	if _, err := listen(dir, path); !errors.Is(err, syscall.EADDRINUSE) {
		t.Fatal("displaced live listener", err)
	}
	ln.SetUnlinkOnClose(false)
	ln.Close()
	replacement, err := listen(dir, path)
	if err != nil {
		t.Fatal("stale socket", err)
	}
	replacement.Close()
	if err := os.WriteFile(path, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := listen(dir, path); err == nil {
		t.Fatal("replaced regular file")
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "keep" {
		t.Fatal("lost regular file", err)
	}
}

func TestClaimProject(t *testing.T) {
	for _, bad := range []string{"", ".", "../workspace", "/a/../b", "/a\x00b"} {
		if (invocation{Cwd: bad}).validProject() {
			t.Fatal(bad)
		}
	}
}
