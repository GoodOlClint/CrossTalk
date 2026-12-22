package antigravity

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/GoodOlClint/crosstalk/internal/harness"
)

func TestPluginOwnership(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS only")
	}
	home := t.TempDir()
	h := NewHarness(home)
	env := harness.InstallEnv{Home: home, Bin: filepath.Join(home, "agent's bin", "crosstalk"), Version: "0.3.0", NoAutoRefresh: true, Run: func(context.Context, string, ...string) ([]byte, error) { return []byte("1.6.2"), nil }}
	ctx := t.Context()
	install := h.InstallSteps(env)[0]
	if err := install.Apply(ctx); err != nil {
		t.Fatal(err)
	}
	dir := pluginDir(home)
	hooks := filepath.Join(dir, "hooks.json")
	for file, keys := range map[string][]string{
		"hooks.json":      {"PreInvocation", "PostInvocation"},
		"mcp_config.json": {"list_agents", "ask", "send_message", "receive_message", "reply"},
	} {
		body, err := os.ReadFile(filepath.Join(dir, file))
		for _, key := range keys {
			if err != nil || !strings.Contains(string(body), key) {
				t.Fatalf("%s missing %s: %v", file, key, err)
			}
		}
	}
	if b, err := os.ReadFile(hooks); err != nil || !strings.Contains(string(b), `agent'\\''s bin`) {
		t.Fatal(string(b), err)
	}
	env.NoAutoRefresh = false
	legacy := installation{Bin: env.Bin, Version: env.Version, NoRefresh: true, Legacy: true}
	for name, data := range legacy.files() {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if h.PluginCheck(ctx, env).OK {
		t.Fatal("legacy hooks reported current")
	}
	if err := h.PluginStep(env).Apply(ctx); err != nil {
		t.Fatal(err)
	}
	if got, err := inspect(home); err != nil || !got.NoRefresh || got.Legacy {
		t.Fatal(got, err)
	}
	env.Version = "0.3.1"
	if err := h.PluginStep(env).Apply(ctx); err != nil {
		t.Fatal(err)
	}
	if got, err := inspect(home); err != nil || !got.NoRefresh || got.Version != env.Version {
		t.Fatal(got, err)
	}
	if err := os.WriteFile(hooks, []byte("user edit"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, step := range []harness.Step{install, h.PluginStep(env), h.UninstallSteps(env)[0]} {
		if err := step.Apply(ctx); err == nil {
			t.Fatal("accepted user edits")
		}
		if b, err := os.ReadFile(hooks); err != nil || string(b) != "user edit" {
			t.Fatal("lost user edit", err)
		}
	}
}

func TestMissingPluginWithLinkedParent(t *testing.T) {
	home := t.TempDir()
	if err := os.Symlink(t.TempDir(), filepath.Join(home, ".gemini")); err != nil {
		t.Fatal(err)
	}
	h := NewHarness(home)
	env := harness.InstallEnv{Home: home, Bin: filepath.Join(home, "crosstalk"), Version: "0.3.0", Run: func(context.Context, string, ...string) ([]byte, error) { return []byte("1.6.2"), nil }}
	if ok, err := h.Registered(env); ok || err != nil {
		t.Errorf("missing plugin held the binary: %v", err)
	}
	if ok, err := h.SetUp(env); ok || err != nil {
		t.Errorf("missing plugin held the state: %v", err)
	}
	if err := h.UninstallSteps(env)[0].Apply(t.Context()); err != nil {
		t.Error(err)
	}
	if err := h.InstallSteps(env)[0].Apply(t.Context()); err == nil {
		t.Fatal("installed through a link")
	}
}

func TestConflictingServer(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, ".gemini", "config")
	if err := os.MkdirAll(path, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "mcp_config.json"), []byte(`{"mcpServers":{"crosstalk_crosstalk":{}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := collision(home); err == nil {
		t.Fatal("ignored same-name server")
	}
}
