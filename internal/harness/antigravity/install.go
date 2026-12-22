package antigravity

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/GoodOlClint/crosstalk/internal/harness"
)

func (*Harness) Found() bool {
	_, err := exec.LookPath("agy")
	return runtime.GOOS == "darwin" && err == nil
}

func (*Harness) InstallWarning() string {
	return "Antigravity CLI is experimental. Review Google's terms on third-party access and possible account suspension before installing. Other Antigravity clients share this plugin directory and may see agent names. Tool calls can consume quota and require approval. Start with agy --no-server."
}

type installation struct {
	Bin, Version string
	NoRefresh    bool
	Legacy       bool
}

func pluginDir(home string) string {
	return filepath.Join(home, ".gemini", "config", "plugins", "crosstalk")
}

func (i installation) files() map[string][]byte {
	encode := func(v any) []byte { b, _ := json.Marshal(v); return append(b, '\n') }
	tools := map[string]any{}
	server := map[string]any{"command": i.Bin, "args": []string{"mcp"}, "tools": tools}
	if i.NoRefresh {
		server["env"] = map[string]string{harness.OffEnv: "1"}
	}
	names := []string{"list_agents", "send_message", "ask", "reply", "receive_message"}
	action := "invocation"
	if i.Legacy {
		names = []string{"receive_message"}
		action = "pre-invocation"
	}
	for _, name := range names {
		tools[name] = map[string]bool{"eager": true}
	}
	cmd := "exec '" + strings.ReplaceAll(i.Bin, "'", "'\\''") + "' hook antigravity " + action
	hook := map[string]any{"type": "command", "command": cmd, "timeout": 2}
	events := map[string]any{"PreInvocation": []any{hook}}
	if !i.Legacy {
		events["PostInvocation"] = []any{hook}
	}
	return map[string][]byte{
		"plugin.json":     encode(map[string]string{"name": "crosstalk", "version": i.Version, "description": "CrossTalk standalone CLI mailbox, managed by crosstalk install."}),
		"mcp_config.json": encode(map[string]any{"mcpServers": map[string]any{"crosstalk": server}}),
		"hooks.json":      encode(map[string]any{"crosstalk": events}),
	}
}

func inspect(home string) (installation, error) {
	if _, err := os.Lstat(pluginDir(home)); errors.Is(err, os.ErrNotExist) {
		return installation{}, nil
	}
	return inspectForWrite(home)
}

func inspectForWrite(home string) (installation, error) {
	var empty installation
	dir := pluginDir(home)
	for path := dir; path != home; path = filepath.Dir(path) {
		if filepath.Dir(path) == path {
			return empty, errors.New("invalid home")
		}
		info, err := os.Lstat(path)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return empty, err
		}
		if err == nil && !info.IsDir() {
			return empty, fmt.Errorf("expected directory at %s", path)
		}
	}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return empty, nil
	}
	if err != nil {
		return empty, err
	}
	conflict := fmt.Errorf("refusing to change unrecognized or edited plugin at %s", dir)
	if len(entries) != 3 {
		return empty, conflict
	}
	files := map[string][]byte{}
	for _, e := range entries {
		if !e.Type().IsRegular() {
			return empty, conflict
		}
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			return empty, err
		}
		files[e.Name()] = data
	}
	var plugin struct{ Version string }
	var cfg struct {
		MCPServers map[string]struct {
			Command string
			Env     map[string]string
		}
	}
	if json.Unmarshal(files["plugin.json"], &plugin) != nil || json.Unmarshal(files["mcp_config.json"], &cfg) != nil {
		return empty, conflict
	}
	s := cfg.MCPServers["crosstalk"]
	old := installation{Bin: s.Command, Version: plugin.Version, NoRefresh: s.Env[harness.OffEnv] == "1", Legacy: !bytes.Contains(files["hooks.json"], []byte(`"PostInvocation"`))}
	if !filepath.IsAbs(old.Bin) || old.Version == "" {
		return empty, conflict
	}
	for name, want := range old.files() {
		if !bytes.Equal(files[name], want) {
			return empty, conflict
		}
	}
	return old, nil
}

func collision(home string) error {
	b, err := os.ReadFile(filepath.Join(home, ".gemini", "config", "mcp_config.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if len(bytes.TrimSpace(b)) == 0 {
		return nil
	}
	var cfg struct{ MCPServers map[string]json.RawMessage }
	if err := json.Unmarshal(b, &cfg); err != nil {
		return err
	}
	if _, ok := cfg.MCPServers["crosstalk_crosstalk"]; ok {
		return errors.New("global server crosstalk_crosstalk conflicts with plugin")
	}
	return nil
}

func (*Harness) RegisteredCommands(env harness.InstallEnv) ([]string, error) {
	old, err := inspect(env.Home)
	if err != nil || old.Bin == "" {
		return nil, err
	}
	return []string{old.Bin}, nil
}

func (*Harness) Registered(env harness.InstallEnv) (bool, error) {
	old, err := inspect(env.Home)
	return old.Bin != "" && old.Bin == env.Bin, err
}
func (*Harness) SetUp(env harness.InstallEnv) (bool, error) {
	old, err := inspect(env.Home)
	return old.Bin != "", err
}

func installVersion(ctx context.Context, env harness.InstallEnv) (string, error) {
	out, err := env.Run(ctx, "agy", "--version")
	if err != nil {
		return "", err
	}
	return checkVersion(strings.TrimSpace(string(out)))
}

func pluginStep(env harness.InstallEnv, upgrade bool) harness.Step {
	dir := pluginDir(env.Home)
	return harness.Step{Title: "Antigravity CLI plugin", Change: "Install CrossTalk in " + dir + " without changing permissions.", Apply: func(ctx context.Context) error {
		if _, err := installVersion(ctx, env); err != nil {
			return err
		}
		if err := collision(env.Home); err != nil {
			return err
		}
		old, err := inspectForWrite(env.Home)
		if err != nil {
			return err
		}
		next := installation{Bin: env.Bin, Version: env.Version, NoRefresh: env.NoAutoRefresh}
		if upgrade {
			if old.Bin != env.Bin {
				return errors.New("registration changed before upgrade")
			}
			next.NoRefresh = old.NoRefresh
		}
		if old == next {
			return nil
		}
		if err := os.MkdirAll(filepath.Dir(dir), 0700); err != nil {
			return err
		}
		stage, err := os.MkdirTemp(filepath.Dir(dir), ".crosstalk-")
		if err != nil {
			return err
		}
		cleanup := next
		defer func() {
			for name, want := range cleanup.files() {
				path := filepath.Join(stage, name)
				if got, err := os.ReadFile(path); err == nil && bytes.Equal(got, want) {
					os.Remove(path)
				}
			}
			os.Remove(stage)
		}()
		for name, data := range next.files() {
			if err := os.WriteFile(filepath.Join(stage, name), data, 0600); err != nil {
				return err
			}
		}
		if err := publishPlugin(stage, dir, old.Bin != ""); err != nil {
			return err
		}
		cleanup = old
		return nil
	}}
}

func (*Harness) PluginStep(env harness.InstallEnv) harness.Step { return pluginStep(env, true) }
func (*Harness) InstallSteps(env harness.InstallEnv) []harness.Step {
	return []harness.Step{pluginStep(env, false)}
}
func (*Harness) UninstallSteps(env harness.InstallEnv) []harness.Step {
	dir := pluginDir(env.Home)
	return []harness.Step{{Title: "Antigravity CLI plugin", Change: "Remove the owned files from " + dir, Apply: func(context.Context) error {
		old, err := inspect(env.Home)
		if err != nil || old.Bin == "" {
			return err
		}
		for name := range old.files() {
			if err := os.Remove(filepath.Join(dir, name)); err != nil {
				return err
			}
		}
		return os.Remove(dir)
	}}}
}

func (*Harness) PluginCheck(_ context.Context, env harness.InstallEnv) harness.CheckResult {
	old, err := inspect(env.Home)
	if err == nil {
		err = collision(env.Home)
	}
	if err != nil {
		return harness.CheckResult{ID: "K2", Detail: err.Error()}
	}
	if old.Legacy || old.Bin != env.Bin || old.Version != env.Version {
		return harness.CheckResult{ID: "K2", Detail: "missing or outdated Antigravity plugin, run crosstalk install antigravity"}
	}
	return harness.CheckResult{ID: "K2", OK: true, Detail: "plugin and hook match " + env.Bin}
}

func (h *Harness) Checks(ctx context.Context, env harness.InstallEnv) []harness.CheckResult {
	cfg := h.PluginCheck(ctx, env)
	warning, err := installVersion(ctx, env)
	v := harness.CheckResult{ID: "K15", OK: true, Detail: "start with agy --no-server and send a prompt to register. Try list_agents on a later prompt if missing. Mail waits for a turn."}
	if err != nil {
		v.OK = false
		v.Detail = err.Error()
	} else if warning != "" {
		v.OK = false
		v.WarnOnly = true
		v.Detail = warning
	}
	results := []harness.CheckResult{cfg, v}
	if cfg.OK {
		k := harness.CheckResult{ID: "K6", OK: true, Detail: "MCP handshake"}
		if err := env.Handshake(ctx, env.Bin, []string{"mcp"}, nil); err != nil {
			k.OK = false
			k.Detail = err.Error()
		}
		results = append(results, k)
	}
	return results
}
