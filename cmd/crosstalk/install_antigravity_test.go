package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestAntigravityStandalone(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("macOS and Linux only")
	}
	home, err := os.MkdirTemp("/tmp", "agytest")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(home)
	bin := installBuild(t, ".")
	host := filepath.Join(home, "antigravity")
	if out, err := exec.Command("go", "build", "-o", host, "./testdata/fakeagy").CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"server-flag", []string{"--server"}},
		{"acp-subcommand", []string{"acp"}},
		{"plain-standalone", nil},
		{"no-server", []string{"--no-server"}},
		{"shared-server", []string{"--log-file=/tmp/cli-server.log", "server", "run"}},
	} {
		subHome, err := os.MkdirTemp("/tmp", "agytest-"+tc.name)
		if err != nil {
			t.Fatal(err)
		}
		defer os.RemoveAll(subHome)
		cmd := exec.Command(host, tc.args...)
		cmd.Env = []string{"HOME=" + subHome, "PATH=/usr/bin:/bin", "CROSSTALK_NO_AUTO_REFRESH=1", "FAKEAGY_BIN=" + bin}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s (%v): %v %s", tc.name, tc.args, err, out)
		}
	}
}

func TestAntigravityUnownedPluginDoesNotBlockUninstall(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("macOS and Linux only")
	}
	home := installSandbox(t, "codex", "agy")
	_, config, _ := installUserFiles(t, home)
	original := installRead(t, config)
	bin := filepath.Join(home, "bin")
	if code, out := installRunCmd(t, "install", "codex", "--yes", "--bin-dir", bin); code != 0 {
		t.Fatal(out)
	}
	file := filepath.Join(home, ".gemini", "config", "plugins", "crosstalk", "plugin.json")
	installWrite(t, file, "foreign")
	if code, out := installRunCmd(t, "uninstall", "--yes", "--bin-dir", bin); code != 0 || !strings.Contains(out, "antigravity: skipped") {
		t.Fatal(out)
	}
	if installRead(t, config) != original || installRead(t, file) != "foreign" {
		t.Fatal("uninstall left Codex registered or touched the foreign plugin")
	}
}

func TestAntigravityExplicitInstall(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("macOS and Linux only")
	}
	home := installSandbox(t)
	bin := filepath.Join(home, "bin")
	config := filepath.Join(home, ".gemini", "config")
	plugin := filepath.Join(config, "plugins", "crosstalk")
	settings := filepath.Join(home, ".gemini", "antigravity-cli", "settings.json")
	if err := os.MkdirAll(filepath.Dir(settings), 0700); err != nil {
		t.Fatal(err)
	}
	const original = `{"permissions":{"allow":["mcp(unrelated/read)"]}}`
	if err := os.WriteFile(settings, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(os.Getenv("PATH"), "agy"), []byte("#!/bin/sh\necho 1.6.2\n"), 0755); err != nil {
		t.Fatal(err)
	}
	run := func(mode string, args ...string) string {
		t.Helper()
		code, out := installRunCmd(t, mode, append(args, "--bin-dir", bin)...)
		if code != 0 {
			t.Fatalf("%s %v: %s", mode, args, out)
		}
		if got, err := os.ReadFile(settings); err != nil || string(got) != original {
			t.Fatal("permissions changed", err)
		}
		return out
	}
	installRunCmd(t, "install", "--yes", "--bin-dir", bin)
	if _, err := os.Stat(plugin); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	out := run("install", "antigravity", "--yes", "--no-auto-refresh")
	if !strings.Contains(out, "quota") {
		t.Fatal(out)
	}
	if b, err := os.ReadFile(filepath.Join(plugin, "hooks.json")); err != nil || !strings.Contains(string(b), `"Stop"`) || strings.Contains(string(b), `"enabled":false`) || strings.Contains(string(b), `"crosstalk-cold-wake"`) {
		t.Fatalf("default install unexpected hooks.json: %s %v", b, err)
	}
	// --no-stop-delivery and --cold-wake validation: must name antigravity and cannot pair with --check.
	if code, out := installRunCmd(t, "install", "--yes", "--no-stop-delivery", "--bin-dir", bin); code != 2 || !strings.Contains(out, "antigravity") {
		t.Fatalf("unnamed --no-stop-delivery: code=%d out=%s", code, out)
	}
	if code, out := installRunCmd(t, "install", "codex", "--yes", "--no-stop-delivery", "--bin-dir", bin); code != 2 || !strings.Contains(out, "antigravity") {
		t.Fatalf("codex --no-stop-delivery: code=%d out=%s", code, out)
	}
	if code, out := installRunCmd(t, "install", "antigravity", "--check", "--no-stop-delivery", "--bin-dir", bin); code != 2 || !strings.Contains(out, "--check") {
		t.Fatalf("check --no-stop-delivery: code=%d out=%s", code, out)
	}
	if code, out := installRunCmd(t, "install", "--yes", "--cold-wake", "--bin-dir", bin); code != 2 || !strings.Contains(out, "antigravity") {
		t.Fatalf("unnamed --cold-wake: code=%d out=%s", code, out)
	}
	if code, out := installRunCmd(t, "install", "codex", "--yes", "--cold-wake", "--bin-dir", bin); code != 2 || !strings.Contains(out, "antigravity") {
		t.Fatalf("codex --cold-wake: code=%d out=%s", code, out)
	}
	if code, out := installRunCmd(t, "install", "antigravity", "--check", "--cold-wake", "--bin-dir", bin); code != 2 || !strings.Contains(out, "--check") {
		t.Fatalf("check --cold-wake: code=%d out=%s", code, out)
	}
	// Explicit --no-stop-delivery + --cold-wake installs both; rollback reinstall with
	// --no-stop-delivery drops cold-wake; plain reinstall resets both to defaults.
	run("install", "antigravity", "--yes", "--no-auto-refresh", "--no-stop-delivery", "--cold-wake")
	if b, err := os.ReadFile(filepath.Join(plugin, "hooks.json")); err != nil || !strings.Contains(string(b), `"enabled":false`) || !strings.Contains(string(b), `"crosstalk-cold-wake"`) {
		t.Fatalf("--no-stop-delivery + --cold-wake hooks.json = %s %v", b, err)
	}
	run("reinstall", "antigravity", "--yes", "--no-auto-refresh", "--no-stop-delivery")
	if b, err := os.ReadFile(filepath.Join(plugin, "hooks.json")); err != nil || !strings.Contains(string(b), `"enabled":false`) || strings.Contains(string(b), `"crosstalk-cold-wake"`) {
		t.Fatalf("rollback reinstall hooks.json = %s %v", b, err)
	}
	run("reinstall", "antigravity", "--yes", "--no-auto-refresh")
	if b, err := os.ReadFile(filepath.Join(plugin, "hooks.json")); err != nil || !strings.Contains(string(b), `"Stop"`) || strings.Contains(string(b), `"enabled":false`) || strings.Contains(string(b), `"crosstalk-cold-wake"`) {
		t.Fatalf("reinstall did not reset defaults: %s %v", b, err)
	}
	out = run("install", "--check")
	if !strings.Contains(installCheckLine(out, "K15", "antigravity"), "PASS") {
		t.Fatal(out)
	}
	if b, err := os.ReadFile(filepath.Join(plugin, "mcp_config.json")); err != nil || !strings.Contains(string(b), "CROSSTALK_NO_AUTO_REFRESH") {
		t.Fatalf("%s %v", b, err)
	}
	run("uninstall", "antigravity", "--yes")
	if _, err := os.Stat(plugin); !os.IsNotExist(err) {
		t.Fatal(err)
	}
}

func TestAntigravityMixedExperimentalInstall(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS only")
	}
	home := installSandbox(t, "codex")
	if err := os.WriteFile(filepath.Join(os.Getenv("PATH"), "agy"), []byte("#!/bin/sh\necho 1.6.6\n"), 0755); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(home, "bin")
	code, out := installRunCmd(t, "install", "codex", "antigravity", "--yes", "--codex-no-daemon-queue", "--no-stop-delivery", "--cold-wake", "--bin-dir", bin)
	if code != 0 {
		t.Fatalf("mixed install failed: %d\n%s", code, out)
	}
	agyHooks := installRead(t, filepath.Join(home, ".gemini", "config", "plugins", "crosstalk", "hooks.json"))
	if !strings.Contains(agyHooks, `"crosstalk-stop"`) || !strings.Contains(agyHooks, `"enabled":false`) || !strings.Contains(agyHooks, `"crosstalk-cold-wake"`) {
		t.Fatalf("mixed install dropped --no-stop-delivery or --cold-wake: %s", agyHooks)
	}
	codexHooks := installRead(t, filepath.Join(home, ".codex", "hooks.json"))
	if !strings.Contains(codexHooks, "session-start") {
		t.Fatalf("mixed install dropped --codex-no-daemon-queue: %s", codexHooks)
	}
}

func TestAntigravityWaitAndColdWakeCLI(t *testing.T) {
	var out, errBuf strings.Builder
	if code := run([]string{"wait", "--help"}, &out, &errBuf); code != 0 || !strings.Contains(out.String(), "usage: crosstalk wait") {
		t.Fatalf("wait --help: code=%d out=%q err=%q", code, out.String(), errBuf.String())
	}
	out.Reset()
	errBuf.Reset()
	if code := run([]string{"wait", "unexpected"}, &out, &errBuf); code != 2 {
		t.Fatalf("wait unexpected: code=%d out=%q err=%q", code, out.String(), errBuf.String())
	}
	for _, sub := range []string{"session-start", "wake-check"} {
		out.Reset()
		errBuf.Reset()
		if code := runHook([]string{"antigravity", sub}, strings.NewReader("{}"), &out, &errBuf); code != 0 || strings.TrimSpace(out.String()) != "{}" {
			t.Fatalf("hook antigravity %s: code=%d out=%q err=%q", sub, code, out.String(), errBuf.String())
		}
	}
}
