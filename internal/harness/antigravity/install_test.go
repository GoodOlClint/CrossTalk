package antigravity

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"

	"github.com/GoodOlClint/crosstalk/internal/harness"
)

func TestPluginOwnership(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("macOS and Linux only")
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
		"hooks.json":      {"PreInvocation", "PostInvocation", "Stop", "hook antigravity stop"},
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

	// Frozen historical byte fixtures: Legacy v0 (pre-only, 1 eager tool) and
	// Legacy v1 (pre+post, 5 eager tools, no Stop). Never regenerate these from
	// current code so backward-compatible upgrade detection is truly pinned.
	quotedBin := strings.ReplaceAll(env.Bin, "'", "'\\''")
	frozenPlugin := `{"description":"CrossTalk standalone CLI mailbox, managed by crosstalk install.","name":"crosstalk","version":"0.3.0"}` + "\n"
	frozenV0 := map[string]string{
		"plugin.json":     frozenPlugin,
		"mcp_config.json": `{"mcpServers":{"crosstalk":{"args":["mcp"],"command":` + mustJSON(t, env.Bin) + `,"env":{"CROSSTALK_NO_AUTO_REFRESH":"1"},"tools":{"receive_message":{"eager":true}}}}}` + "\n",
		"hooks.json":      `{"crosstalk":{"PreInvocation":[{"command":` + mustJSON(t, "exec '"+quotedBin+"' hook antigravity pre-invocation") + `,"timeout":2,"type":"command"}]}}` + "\n",
	}
	frozenV1 := map[string]string{
		"plugin.json":     frozenPlugin,
		"mcp_config.json": `{"mcpServers":{"crosstalk":{"args":["mcp"],"command":` + mustJSON(t, env.Bin) + `,"env":{"CROSSTALK_NO_AUTO_REFRESH":"1"},"tools":{"ask":{"eager":true},"list_agents":{"eager":true},"receive_message":{"eager":true},"reply":{"eager":true},"send_message":{"eager":true}}}}}` + "\n",
		"hooks.json":      `{"crosstalk":{"PostInvocation":[{"command":` + mustJSON(t, "exec '"+quotedBin+"' hook antigravity invocation") + `,"timeout":2,"type":"command"}],"PreInvocation":[{"command":` + mustJSON(t, "exec '"+quotedBin+"' hook antigravity invocation") + `,"timeout":2,"type":"command"}]}}` + "\n",
	}
	env.NoAutoRefresh = false
	for name, fixture := range map[string]map[string]string{"legacyV0": frozenV0, "legacyV1": frozenV1} {
		for file, data := range fixture {
			if err := os.WriteFile(filepath.Join(dir, file), []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
		}
		if ok, err := h.Registered(env); !ok || err != nil {
			t.Fatalf("%s Registered = %v %v, want true", name, ok, err)
		}
		if h.PluginCheck(ctx, env).OK {
			t.Fatalf("%s reported current", name)
		}
		if err := h.PluginStep(env).Apply(ctx); err != nil {
			t.Fatalf("%s upgrade: %v", name, err)
		}
		if got, err := inspect(home); err != nil || !got.NoRefresh || got.Layout != layoutCurrent {
			t.Fatalf("%s after upgrade = %+v %v", name, got, err)
		}
	}

	// Explicit --no-stop-delivery opt-out must survive automatic upgrades,
	// while a plain reinstall (InstallSteps without the flag) resets to default.
	noStopEnv := env
	noStopEnv.Experimental = map[string]bool{NoStopDeliveryOption: true}
	if err := h.InstallSteps(noStopEnv)[0].Apply(ctx); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(hooks); err != nil || !strings.Contains(string(b), `"crosstalk-stop"`) || !strings.Contains(string(b), `"enabled":false`) {
		t.Fatalf("expected disabled crosstalk-stop hook: %s %v", b, err)
	}
	if !h.PluginCheck(ctx, env).OK {
		t.Fatal("opt-out layout failed PluginCheck")
	}
	env.Version = "0.3.1"
	if err := h.PluginStep(env).Apply(ctx); err != nil {
		t.Fatal(err)
	}
	if got, err := inspect(home); err != nil || got.Layout != layoutNoStop || got.Version != env.Version {
		t.Fatalf("upgrade lost --no-stop-delivery opt-out: %+v %v", got, err)
	}
	// Plain reinstall resets to default-on Stop delivery.
	if err := h.InstallSteps(env)[0].Apply(ctx); err != nil {
		t.Fatal(err)
	}
	if got, err := inspect(home); err != nil || got.Layout != layoutCurrent || got.ColdWake {
		t.Fatalf("reinstall did not reset to default Stop delivery: %+v %v", got, err)
	}

	// Explicit --cold-wake opt-in composes with --no-stop-delivery, survives
	// automatic upgrades, and rolls back cleanly while preserving --no-stop-delivery.
	coldEnv := env
	coldEnv.Experimental = map[string]bool{ColdWakeOption: true, NoStopDeliveryOption: true}
	if err := h.InstallSteps(coldEnv)[0].Apply(ctx); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(hooks); err != nil || !strings.Contains(string(b), `"crosstalk-cold-wake"`) || !strings.Contains(string(b), "hook antigravity session-start") || !strings.Contains(string(b), "hook antigravity wake-check") || !strings.Contains(string(b), `"crosstalk-stop"`) {
		t.Fatalf("cold-wake + no-stop hooks.json = %s %v", b, err)
	}
	if !h.PluginCheck(ctx, env).OK {
		t.Fatal("cold-wake layout failed PluginCheck")
	}
	env.Version = "0.3.2"
	if err := h.PluginStep(env).Apply(ctx); err != nil {
		t.Fatal(err)
	}
	if got, err := inspect(home); err != nil || !got.ColdWake || got.Layout != layoutNoStop || got.Version != env.Version {
		t.Fatalf("upgrade lost --cold-wake / --no-stop-delivery: %+v %v", got, err)
	}
	// Rollback for downgrade: reinstall with --no-stop-delivery drops cold-wake
	// while preserving the Stop opt-out (recognized by pre-cold-wake binaries).
	rollbackEnv := env
	rollbackEnv.Experimental = map[string]bool{NoStopDeliveryOption: true}
	if err := h.InstallSteps(rollbackEnv)[0].Apply(ctx); err != nil {
		t.Fatal(err)
	}
	if got, err := inspect(home); err != nil || got.ColdWake || got.Layout != layoutNoStop {
		t.Fatalf("rollback did not drop --cold-wake while preserving --no-stop-delivery: %+v %v", got, err)
	}
	if b, err := os.ReadFile(hooks); err != nil || strings.Contains(string(b), "crosstalk-cold-wake") {
		t.Fatalf("rollback left crosstalk-cold-wake in hooks.json: %s %v", b, err)
	}
	// Plain reinstall resets both flags back to defaults.
	if err := h.InstallSteps(env)[0].Apply(ctx); err != nil {
		t.Fatal(err)
	}
	if got, err := inspect(home); err != nil || got.ColdWake || got.Layout != layoutCurrent {
		t.Fatalf("plain reinstall did not reset defaults: %+v %v", got, err)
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

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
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

func TestUnsupportedAtomicReplacePreservesOldPlugin(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("macOS and Linux only")
	}
	home := t.TempDir()
	h := NewHarness(home)
	env := harness.InstallEnv{
		Home:    home,
		Bin:     filepath.Join(home, "bin", "crosstalk"),
		Version: "0.4.0",
		Run:     func(context.Context, string, ...string) ([]byte, error) { return []byte("1.6.6"), nil },
	}
	ctx := t.Context()
	if err := h.InstallSteps(env)[0].Apply(ctx); err != nil {
		t.Fatal(err)
	}
	dir := pluginDir(home)
	before := map[string]string{}
	for _, name := range []string{"plugin.json", "mcp_config.json", "hooks.json"} {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		before[name] = string(b)
	}
	orig := publishPluginFn
	publishPluginFn = func(string, string, bool) error { return syscall.ENOSYS }
	t.Cleanup(func() { publishPluginFn = orig })

	env.Version = "0.4.1"
	if err := h.PluginStep(env).Apply(ctx); err == nil {
		t.Fatal("expected unsupported atomic replace to fail")
	}
	for name, want := range before {
		got, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil || string(got) != want {
			t.Fatalf("%s modified on failed atomic replace: got=%q want=%q err=%v", name, got, want, err)
		}
	}
	entries, err := os.ReadDir(filepath.Dir(dir))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".crosstalk-") {
			t.Fatalf("staging dir leaked after failed atomic replace: %s", e.Name())
		}
	}
}
