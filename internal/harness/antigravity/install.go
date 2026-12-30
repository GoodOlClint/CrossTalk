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

const (
	NoStopDeliveryOption = "antigravity-no-stop-delivery"
	ColdWakeOption       = "antigravity-cold-wake"
)

// publishPluginFn is swapped only in unit tests to simulate unsupported atomic
// rename errors on filesystems without RENAME_EXCHANGE / RENAME_SWAP.
var publishPluginFn = publishPlugin

func (*Harness) Found() bool {
	_, err := exec.LookPath("agy")
	return (runtime.GOOS == "darwin" || runtime.GOOS == "linux") && err == nil
}

func (*Harness) InstallWarning() string {
	return "Antigravity CLI is experimental. Review Google's terms on third-party access and possible account suspension before installing. Other Antigravity clients share this plugin directory and may see agent names. Tool calls, end-of-turn continuations, and optional --cold-wake turns can consume quota and require approval (pass --no-stop-delivery to disable continuations; pass --cold-wake to auto-arm crosstalk wait for verified local peers, during which paired-host remote mail waits for the next prompt). Works with standalone agy on macOS and Linux (and agy server on macOS)."
}

type pluginLayout int

const (
	layoutCurrent  pluginLayout = iota // 5 eager tools, PreInvocation + PostInvocation + Stop
	layoutNoStop                       // 5 eager tools, PreInvocation + PostInvocation + disabled Stop
	layoutLegacyV1                     // 5 eager tools, PreInvocation + PostInvocation (no Stop)
	layoutLegacyV0                     // 1 eager tool, pre-invocation (PreInvocation only)
)

func (l pluginLayout) legacy() bool { return l == layoutLegacyV0 || l == layoutLegacyV1 }

type installation struct {
	Bin, Version string
	NoRefresh    bool
	Layout       pluginLayout
	ColdWake     bool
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
	if i.Layout == layoutLegacyV0 {
		names = []string{"receive_message"}
		action = "pre-invocation"
	}
	for _, name := range names {
		tools[name] = map[string]bool{"eager": true}
	}
	quoted := "'" + strings.ReplaceAll(i.Bin, "'", "'\\''") + "'"
	invHook := map[string]any{"type": "command", "command": "exec " + quoted + " hook antigravity " + action, "timeout": 2}
	stopHook := map[string]any{"type": "command", "command": "exec " + quoted + " hook antigravity stop", "timeout": 2}
	events := map[string]any{"PreInvocation": []any{invHook}}
	if i.Layout != layoutLegacyV0 {
		events["PostInvocation"] = []any{invHook}
	}
	hooks := map[string]any{"crosstalk": events}
	switch i.Layout {
	case layoutCurrent:
		events["Stop"] = []any{stopHook}
	case layoutNoStop:
		hooks["crosstalk-stop"] = map[string]any{"enabled": false, "Stop": []any{stopHook}}
	}
	if i.ColdWake && !i.Layout.legacy() {
		sessionStartHook := map[string]any{"type": "command", "command": "exec " + quoted + " hook antigravity session-start", "timeout": 2}
		wakeCheckHook := map[string]any{"type": "command", "command": "exec " + quoted + " hook antigravity wake-check", "timeout": 2}
		hooks["crosstalk-cold-wake"] = map[string]any{
			"SessionStart":  []any{sessionStartHook},
			"PreInvocation": []any{wakeCheckHook},
		}
	}
	return map[string][]byte{
		"plugin.json":     encode(map[string]string{"name": "crosstalk", "version": i.Version, "description": "CrossTalk standalone CLI mailbox, managed by crosstalk install."}),
		"mcp_config.json": encode(map[string]any{"mcpServers": map[string]any{"crosstalk": server}}),
		"hooks.json":      encode(hooks),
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
	if !filepath.IsAbs(s.Command) || plugin.Version == "" {
		return empty, conflict
	}
	for _, layout := range []pluginLayout{layoutCurrent, layoutNoStop, layoutLegacyV1, layoutLegacyV0} {
		coldOptions := []bool{false}
		if !layout.legacy() {
			coldOptions = []bool{false, true}
		}
		for _, coldWake := range coldOptions {
			candidate := installation{Bin: s.Command, Version: plugin.Version, NoRefresh: s.Env[harness.OffEnv] == "1", Layout: layout, ColdWake: coldWake}
			matched := true
			for name, want := range candidate.files() {
				if !bytes.Equal(files[name], want) {
					matched = false
					break
				}
			}
			if matched {
				return candidate, nil
			}
		}
	}
	return empty, conflict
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
		next := installation{Bin: env.Bin, Version: env.Version, NoRefresh: env.NoAutoRefresh, Layout: layoutCurrent, ColdWake: env.Experimental[ColdWakeOption]}
		if env.Experimental[NoStopDeliveryOption] {
			next.Layout = layoutNoStop
		}
		if upgrade {
			if old.Bin != env.Bin {
				return errors.New("registration changed before upgrade")
			}
			next.NoRefresh = old.NoRefresh
			next.ColdWake = old.ColdWake
			if old.Layout == layoutNoStop {
				next.Layout = layoutNoStop
			}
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
		if err := publishPluginFn(stage, dir, old.Bin != ""); err != nil {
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
	if old.Layout.legacy() || old.Bin != env.Bin || old.Version != env.Version {
		return harness.CheckResult{ID: "K2", Detail: "missing or outdated Antigravity plugin, run crosstalk install antigravity"}
	}
	return harness.CheckResult{ID: "K2", OK: true, Detail: "plugin and hook match " + env.Bin}
}

func (h *Harness) Checks(ctx context.Context, env harness.InstallEnv) []harness.CheckResult {
	cfg := h.PluginCheck(ctx, env)
	warning, err := installVersion(ctx, env)
	v := harness.CheckResult{ID: "K15", OK: true, Detail: "start agy (standalone or agy --server) and send a prompt to register. Try list_agents on a later prompt if missing. Mail waits for a turn unless crosstalk wait is running (manual or --cold-wake, local peers only); under agy server, closed tabs stay registered until agy server stop or restart."}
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
