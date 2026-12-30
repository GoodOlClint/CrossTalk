package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/GoodOlClint/crosstalk/internal/harness"
	"github.com/GoodOlClint/crosstalk/internal/harness/antigravity"
	"github.com/GoodOlClint/crosstalk/internal/harness/codex"
	"github.com/GoodOlClint/crosstalk/internal/mcpserver"
	"github.com/GoodOlClint/crosstalk/internal/registry"
	"github.com/GoodOlClint/crosstalk/internal/remote"
	"github.com/GoodOlClint/crosstalk/internal/upgrade"
)

// installHarnesses builds the harness list install runs against; a test swaps it.
var installHarnesses = harnesses

const installUsageFmt = `usage: crosstalk install   [%[1]s] [--yes] [--path] [--bin-dir DIR] [--skip-rule-port] [--no-auto-refresh] [--check] [--codex-no-daemon-queue] [--no-stop-delivery] [--cold-wake] [--remote --bind ADDR [--port N] [--alias NAME]]
       crosstalk uninstall [%[1]s] [--yes] [--purge] [--bin-dir DIR]
       crosstalk reinstall [%[1]s] [--yes] [--path] [--bin-dir DIR] [--skip-rule-port] [--no-auto-refresh] [--codex-no-daemon-queue] [--no-stop-delivery] [--cold-wake] [--remote --bind ADDR [--port N] [--alias NAME]]

  --no-auto-refresh        write CROSSTALK_NO_AUTO_REFRESH=1 into each registration: a running shim then never re-execs itself
                           when its binary is replaced (restart it by hand)
  --codex-no-daemon-queue  EXPERIMENTAL, Codex only, macOS only, off unless given: wake an idle codex --no-daemon session
                           through Codex's local queue when a message arrives; each wake is a paid model turn
  --no-stop-delivery       Antigravity only: disable the Stop hook that continues a finishing turn when a direct peer message
                           arrives (reinstall resets to enabled unless this flag is passed; automatic upgrades preserve it)
  --cold-wake              EXPERIMENTAL, Antigravity only, off unless given: add SessionStart and PreInvocation hooks that ask
                           the agent to run crosstalk wait in the background so verified local peer mail wakes an idle session;
                           each wake is a paid model turn, and while parked paired-host remote mail waits for the next prompt
                           (reinstall resets to off unless this flag is passed; automatic upgrades preserve it)
`

// installNames returns the sorted names of the harnesses that implement harness.Installer.
func installNames(hs []harness.Harness) []string {
	var names []string
	for _, h := range hs {
		if _, ok := h.(harness.Installer); ok {
			names = append(names, string(h.Name()))
		}
	}
	slices.Sort(names)
	return names
}

// nor joins names as "a, b nor c".
func nor(names []string) string {
	if len(names) < 2 {
		return strings.Join(names, "")
	}
	return strings.Join(names[:len(names)-1], ", ") + " nor " + names[len(names)-1]
}

func installUsage(names []string) string {
	return fmt.Sprintf(installUsageFmt, strings.Join(names, "|"))
}

// usageNames is the name list for argument errors, printed before the
// harnesses are otherwise built; ok is false when they cannot be built.
func usageNames() (names []string, ok bool) {
	dir, err := registry.DefaultDir()
	if err != nil {
		return nil, false
	}
	hs, err := installHarnesses(dir)
	if err != nil {
		return nil, false
	}
	return installNames(hs), true
}

type installOpts struct {
	mode                                        string
	names                                       []string
	yes, path, purge, check, noPort, noRefresh  bool
	binDir                                      string
	remote, queueWake, noStopDelivery, coldWake bool
	bind, alias                                 string
	port                                        int
	set                                         map[string]bool
}

func parseInstallArgs(mode string, args []string) (installOpts, error) {
	o := installOpts{mode: mode}
	fs := flag.NewFlagSet(mode, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.BoolVar(&o.yes, "yes", false, "")
	fs.StringVar(&o.binDir, "bin-dir", "", "")
	if mode == "uninstall" {
		fs.BoolVar(&o.purge, "purge", false, "")
	} else {
		fs.BoolVar(&o.path, "path", false, "")
		fs.BoolVar(&o.noPort, "skip-rule-port", false, "")
		fs.BoolVar(&o.noRefresh, "no-auto-refresh", false, "")
		fs.BoolVar(&o.remote, "remote", false, "")
		fs.BoolVar(&o.queueWake, "codex-no-daemon-queue", false, "")
		fs.BoolVar(&o.noStopDelivery, "no-stop-delivery", false, "")
		fs.BoolVar(&o.coldWake, "cold-wake", false, "")
		fs.StringVar(&o.bind, "bind", "", "")
		fs.IntVar(&o.port, "port", 0, "")
		fs.StringVar(&o.alias, "alias", "", "")
	}
	if mode == "install" {
		fs.BoolVar(&o.check, "check", false, "")
	}
	for {
		if err := fs.Parse(args); err != nil {
			return o, err
		}
		if fs.NArg() == 0 {
			break
		}
		n := fs.Arg(0)
		o.names = append(o.names, n)
		args = fs.Args()[1:]
	}
	o.set = map[string]bool{}
	fs.Visit(func(f *flag.Flag) { o.set[f.Name] = true })
	for _, n := range []string{"bind", "port", "alias"} {
		if o.set[n] && !o.remote {
			return o, fmt.Errorf("--%s needs --remote", n)
		}
	}
	if o.queueWake && codex.QueueWakeOS != "darwin" {
		return o, errors.New("--codex-no-daemon-queue is macOS only")
	}
	if o.queueWake && len(o.names) > 0 && !slices.Contains(o.names, "codex") {
		return o, errors.New("--codex-no-daemon-queue is for codex")
	}
	if o.noStopDelivery && o.check {
		return o, errors.New("--no-stop-delivery cannot be used with --check")
	}
	if o.noStopDelivery && !slices.Contains(o.names, "antigravity") {
		return o, errors.New("--no-stop-delivery requires naming antigravity")
	}
	if o.coldWake && o.check {
		return o, errors.New("--cold-wake cannot be used with --check")
	}
	if o.coldWake && !slices.Contains(o.names, "antigravity") {
		return o, errors.New("--cold-wake requires naming antigravity")
	}
	if o.remote && o.yes && !o.set["bind"] {
		return o, errors.New("--remote with --yes needs --bind ADDR; nothing remote is set up without it")
	}
	return o, nil
}

func (o installOpts) cfgFlags() cfgFlags {
	f := cfgFlags{bind: o.bind, port: o.port, alias: o.alias, set: map[string]bool{}}
	for _, n := range []string{"bind", "port", "alias"} {
		f.set[n] = o.set[n]
	}
	return f
}

func installRun(ctx context.Context, name string, args ...string) ([]byte, error) {
	var stderr bytes.Buffer
	c := upgrade.Command(ctx, name, args...)
	c.Stderr = &stderr
	out, err := c.Output()
	if err != nil {
		return out, fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

type installTarget struct {
	name string
	in   harness.Installer
}

// runInstall is install, uninstall and reinstall. tty reports that in is a
// terminal a person can answer prompts on.
func runInstall(mode string, args []string, in io.Reader, tty bool, stdout, stderr io.Writer) int {
	o, err := parseInstallArgs(mode, args)
	known, ok := usageNames()
	if ok {
		for _, n := range o.names {
			if !slices.Contains(known, n) {
				fmt.Fprintf(stderr, "crosstalk %s: unknown harness %q\n%s", mode, n, installUsage(known))
				return 2
			}
		}
	}
	if err != nil {
		fmt.Fprintf(stderr, "crosstalk %s: %v\n%s", mode, err, installUsage(known))
		return 2
	}
	home, err := os.UserHomeDir()
	if err != nil {
		fmt.Fprintf(stderr, "crosstalk %s: %v\n", mode, err)
		return 1
	}
	var brewBin string
	if o.binDir == "" {
		o.binDir = filepath.Join(home, ".local", "bin")
		if exe, err := installExecutable(); err == nil {
			switch bin, linked, ok := installHomebrew(exe); {
			case ok && linked:
				brewBin, o.binDir = bin, filepath.Dir(bin)
				if old := filepath.Join(home, ".local", "bin", "crosstalk"); mode != "uninstall" {
					if _, err := os.Stat(old); err == nil {
						fmt.Fprintf(stdout, "%s from an earlier install is left in place; rm %s removes it\n", old, old)
					}
				}
			case ok:
				fmt.Fprintf(stdout, "Homebrew's keg is not linked into its prefix (%s is missing or points elsewhere); using %s instead\n", bin, o.binDir)
			}
		}
	}
	if o.binDir, err = filepath.Abs(o.binDir); err != nil {
		fmt.Fprintf(stderr, "crosstalk %s: %v\n", mode, err)
		return 2
	}
	stateDir, err := registry.DefaultDir()
	if err != nil {
		fmt.Fprintf(stderr, "crosstalk %s: %v\n", mode, err)
		return 1
	}
	hs, err := installHarnesses(stateDir)
	if err != nil {
		fmt.Fprintf(stderr, "crosstalk %s: %v\n", mode, err)
		return 1
	}
	known = installNames(hs)
	var all, targets []installTarget
	for _, h := range hs {
		if i, ok := h.(harness.Installer); ok {
			all = append(all, installTarget{string(h.Name()), i})
		}
	}
	slices.SortFunc(all, func(a, b installTarget) int { return strings.Compare(a.name, b.name) })
	for _, t := range all {
		named := slices.Contains(o.names, t.name)
		explicit, optIn := t.in.(harness.ExplicitInstaller)
		if optIn && !named && mode != "uninstall" && !o.check {
			if len(o.names) == 0 && t.in.Found() {
				fmt.Fprintf(stdout, "%s: skipped, use crosstalk install %s to opt in\n", t.name, t.name)
			}
			known = slices.DeleteFunc(known, func(name string) bool { return name == t.name })
			continue
		}
		switch {
		case len(o.names) > 0 && !named:
		case !t.in.Found() && named:
			fmt.Fprintf(stderr, "%s: not found on PATH\n", t.name)
			return 1
		case !t.in.Found():
			fmt.Fprintf(stdout, "%s: not found on PATH, skipped\n", t.name)
		default:
			if optIn && mode == "uninstall" && !named {
				if _, err := t.in.SetUp(harness.InstallEnv{Home: home}); err != nil {
					fmt.Fprintf(stdout, "%s: skipped, %v\n", t.name, err)
					continue
				}
			}
			if optIn && mode != "uninstall" && !o.check {
				fmt.Fprintln(stdout, explicit.InstallWarning())
			}
			targets = append(targets, t)
		}
	}
	if len(targets) == 0 {
		fmt.Fprintf(stderr, "crosstalk: neither %s is on PATH\n", nor(known))
		return 1
	}
	env := harness.InstallEnv{
		Bin:           filepath.Join(o.binDir, "crosstalk"),
		Version:       mcpserver.Version,
		Home:          home,
		Run:           installRun,
		Handshake:     installHandshake,
		SkipRulePort:  o.noPort,
		NoAutoRefresh: o.noRefresh,
		Marketplace:   installMarketplace(),
		StateDir:      stateDir,
		Out:           stdout,
	}
	if mode != "uninstall" {
		if o.queueWake {
			if env.Experimental == nil {
				env.Experimental = map[string]bool{}
			}
			env.Experimental[codex.QueueWakeOption] = true
		}
		if o.noStopDelivery {
			if env.Experimental == nil {
				env.Experimental = map[string]bool{}
			}
			env.Experimental[antigravity.NoStopDeliveryOption] = true
		}
		if o.coldWake {
			if env.Experimental == nil {
				env.Experimental = map[string]bool{}
			}
			env.Experimental[antigravity.ColdWakeOption] = true
		}
	}
	ctx := context.Background()
	cfgDir := filepath.Join(home, ".config", "crosstalk")
	var remoteSteps []harness.Step
	if mode != "uninstall" && o.remote && o.set["bind"] && !o.check {
		if remoteSteps, err = remoteEnableSteps(home, cfgDir, env.Bin, o.cfgFlags(), stdout); err != nil {
			fmt.Fprintf(stderr, "crosstalk %s: %v\n", mode, err)
			if errors.As(err, new(errUsage)) {
				return 2
			}
			return 1
		}
	}
	var stopFirst bool
	if mode == "uninstall" && o.purge {
		held, err := remote.GatewayLockHeld(stateDir)
		if err != nil {
			fmt.Fprintf(stderr, "crosstalk %s: %v\n", mode, err)
			return 1
		}
		if _, _, present, owned, _ := unitOwnership(home, cfgDir); held && present && owned {
			if unitKeep(all, targets, env) == "" {
				stopFirst, held = true, false
			} else {
				held = false
			}
		}
		if held {
			fmt.Fprintf(stderr, "crosstalk %s: %s\n", mode, gatewayRunningMsg(stateDir))
			return 1
		}
	}
	if o.check {
		if installChecks(ctx, stdout, targets, env, len(o.names) == 0) {
			return 1
		}
		return 0
	}
	type group struct {
		title string
		steps []harness.Step
	}
	var groups []group
	if mode != "uninstall" {
		groups = append(groups, group{"crosstalk", []harness.Step{installBinaryStep(env.Bin, brewBin != "")}})
	}
	if mode != "uninstall" {
		if _, _, present, owned, _ := unitOwnership(home, cfgDir); present && owned {
			groups = append(groups, group{"gateway", []harness.Step{gatewayRestartStep(home, cfgDir, stateDir, env.Bin, stdout)}})
		}
	}
	if stopFirst {
		groups = append(groups, group{"gateway", []harness.Step{{
			Title:  "stop the gateway",
			Change: "stop the login unit that runs it; purge is refused if a gateway still holds gateway.lock afterwards",
			Apply: func(ctx context.Context) error {
				if _, _, _, owned, _ := unitOwnership(home, cfgDir); !owned {
					return errors.New(gatewayRunningMsg(stateDir) + "; the login unit changed meanwhile and is not CrossTalk's to stop")
				}
				if why := unitKeep(all, targets, env); why != "" {
					return fmt.Errorf("%s; the login unit stays because %s", gatewayRunningMsg(stateDir), why)
				}
				unitStop(ctx)
				if held, err := remote.GatewayLockHeld(stateDir); err != nil {
					return err
				} else if held {
					return errors.New(gatewayRunningMsg(stateDir))
				}
				return nil
			},
		}}})
	}
	for _, t := range targets {
		var steps []harness.Step
		if mode == "uninstall" {
			steps = append(t.in.UninstallSteps(env), harness.Step{
				Title:  "upgrade markers",
				Change: "delete the " + t.name + " upgrade marker in every version directory under " + filepath.Join(stateDir, "upgrade"),
				Apply:  func(context.Context) error { return upgrade.ClearMarkers(stateDir, t.name) },
			})
		} else {
			steps = t.in.InstallSteps(env)
		}
		groups = append(groups, group{t.name, steps})
	}
	if mode == "uninstall" {
		groups = append(groups, group{"crosstalk", installRemoveSteps(o, all, targets, env, stateDir, stdout)})
	}

	if !tty && !o.yes {
		for _, g := range groups {
			fmt.Fprintf(stdout, "== %s\n", g.title)
			for _, s := range g.steps {
				fmt.Fprintf(stdout, "- %s\n%s\n", s.Title, installIndent(s.Change))
			}
		}
		if files := installPathFiles(runtime.GOOS, home); o.path && len(files) > 0 {
			s := installPathStep(o.binDir, files)
			fmt.Fprintf(stdout, "- %s\n%s\n", s.Title, installIndent(s.Change))
		}
		fmt.Fprintf(stderr, "crosstalk %s: no terminal to confirm on; nothing changed. Run it in a terminal or pass --yes.\n", mode)
		return 2
	}
	lockCtx, stopSignals := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	release, err := upgrade.Lock(lockCtx, stateDir, func() {
		fmt.Fprintf(stdout, "waiting for %s: a CrossTalk session is running the upgrade follow-up\n", upgrade.LockPath(stateDir))
	})
	stopSignals()
	if err != nil {
		fmt.Fprintf(stderr, "crosstalk %s: %v\n", mode, err)
		return 1
	}
	defer release()
	answers := bufio.NewReader(in)
	for _, g := range groups {
		fmt.Fprintf(stdout, "== %s\n", g.title)
		for _, s := range g.steps {
			fmt.Fprintf(stdout, "- %s\n%s\n", s.Title, installIndent(s.Change))
			if !o.yes && !installConfirm(answers, stdout) {
				fmt.Fprintln(stderr, "stopped: step declined")
				return 1
			}
			if err := s.Apply(ctx); err != nil {
				fmt.Fprintf(stderr, "%s: %s: %v\n", g.title, s.Title, err)
				return 1
			}
		}
	}
	if mode == "uninstall" {
		return 0
	}
	files := installPathFiles(runtime.GOOS, home)
	if len(files) > 0 && (o.path || !o.yes) && !installOnLoginPath(o.binDir) {
		s := installPathStep(o.binDir, files)
		fmt.Fprintf(stdout, "- %s\n%s\n", s.Title, installIndent(s.Change))
		if o.path && o.yes || installConfirm(answers, stdout) {
			if err := s.Apply(ctx); err != nil {
				fmt.Fprintf(stderr, "PATH: %v\n", err)
				return 1
			}
		}
	}
	if !installRemoteGroup(ctx, o, home, cfgDir, env.Bin, remoteSteps, tty, answers, stdout, stderr) {
		return 1
	}
	failed := installChecks(ctx, stdout, targets, env, false)
	installMarkers(ctx, targets, env, cfgDir, stderr)
	fmt.Fprintln(stdout, "A running session that already has a CrossTalk server switches to the new binary on its own once it is idle, unless refresh is off (CROSSTALK_NO_AUTO_REFRESH=1) or the session started before refresh existed. Restart those, and any session started before CrossTalk was registered, which has no server to list (in Claude, /mcp and reconnect also works); crosstalk install --check (K11) lists shims that have not refreshed.")
	if failed {
		return 1
	}
	return 0
}

// installMarkers writes the upgrade marker of each target whose K1 passes,
// and of the gateway when CrossTalk's login unit runs it on env.Bin.
func installMarkers(ctx context.Context, targets []installTarget, env harness.InstallEnv, cfgDir string, stderr io.Writer) {
	var done []string
	for _, t := range targets {
		if pu, ok := t.in.(harness.PluginUpdater); ok && pu.PluginCheck(ctx, env).OK {
			done = append(done, markerKey(t.name, env.Home))
		}
	}
	if unitOwned(env.Home, cfgDir) && gatewayOnBin(ctx, env.StateDir, env.Bin, 0) == nil {
		done = append(done, "gateway")
	}
	for _, n := range done {
		if err := upgrade.MarkDone(env.StateDir, env.Version, n); err != nil {
			fmt.Fprintf(stderr, "upgrade marker %s: %v\n", n, err)
		}
	}
}

// installStillRegistered names the harnesses outside targets that still need
// what uninstall would delete: with setUp, any CrossTalk setup whatever binary
// it names, otherwise only a config that runs env.Bin. It looks at config
// files whether or not the harness CLI is on PATH. An error means a config
// could not be read, so the binary and state must stay.
// A target is checked only for config its own uninstall leaves behind
// (harness.Leftover).
func installStillRegistered(all, targets []installTarget, env harness.InstallEnv, setUp bool) ([]string, error) {
	var out []string
	var errs []error
	for _, t := range all {
		if slices.ContainsFunc(targets, func(x installTarget) bool { return x.name == t.name }) {
			l, ok := t.in.(harness.Leftover)
			if !ok {
				continue
			}
			what, err := l.Leftover(env, setUp)
			if err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", t.name, err))
			}
			if what != "" {
				out = append(out, t.name+" ("+what+")")
			}
			continue
		}
		check := t.in.Registered
		if setUp {
			check = t.in.SetUp
		}
		ok, err := check(env)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", t.name, err))
		}
		if ok {
			out = append(out, t.name)
		}
	}
	return out, errors.Join(errs...)
}

// installKeep reports why the binary (setUp false) or the state (setUp true)
// stays, or "" when nothing else needs it.
func installKeep(all, targets []installTarget, env harness.InstallEnv, setUp bool) string {
	still, err := installStillRegistered(all, targets, env, setUp)
	switch {
	case err != nil:
		return "cannot tell whether another harness still needs it: " + err.Error()
	case len(still) > 0 && setUp:
		return strings.Join(still, ", ") + " is still set up"
	case len(still) > 0:
		return strings.Join(still, ", ") + " still runs it"
	}
	return ""
}

// unitKeep is installKeep for the login unit: it also asks about the binary
// the unit runs when that is not env.Bin.
func unitKeep(all, targets []installTarget, env harness.InstallEnv) string {
	if why := installKeep(all, targets, env, false); why != "" {
		return why
	}
	_, content, _, _, _ := unitOwnership(env.Home, filepath.Join(env.Home, ".config", "crosstalk"))
	if bin := unitBinary(content); bin != "" && bin != env.Bin {
		env.Bin = bin
		return installKeep(all, targets, env, false)
	}
	return ""
}

// installRemoveSteps delete the binary and, with --purge, the state dir,
// each only when no other harness still runs the binary.
func installRemoveSteps(o installOpts, all, targets []installTarget, env harness.InstallEnv, stateDir string, w io.Writer) []harness.Step {
	cfgDir := filepath.Join(env.Home, ".config", "crosstalk")
	var steps []harness.Step
	if u, ok := unitUninstallStep(env.Home, cfgDir, func() string { return unitKeep(all, targets, env) }, w); ok {
		steps = append(steps, u)
	}
	steps = append(steps, harness.Step{
		Title:  "binary",
		Change: "delete " + env.Bin + " and the PATH lines install marked, unless another harness still runs it",
		Apply: func(ctx context.Context) error {
			if why := installKeep(all, targets, env, false); why != "" {
				fmt.Fprintf(w, "    kept %s: %s\n", env.Bin, why)
				return nil
			}
			if err := installRemovePath(installPathFiles(runtime.GOOS, env.Home), installPathLine(filepath.Dir(env.Bin))); err != nil {
				return err
			}
			if _, _, brew := installHomebrew(env.Bin); brew {
				fmt.Fprintf(w, "    Homebrew owns %s; run brew uninstall crosstalk\n", env.Bin)
				return nil
			}
			if err := os.Remove(env.Bin); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			return nil
		},
	})
	if !o.purge {
		return steps
	}
	return append(steps, harness.Step{
		Title:  "state",
		Change: "delete " + stateDir + " (journals, tokens, descriptors) and " + cfgDir + " (remote config, host key, peers) unless another harness is still installed, a shim is running or a gateway is running",
		Apply: func(ctx context.Context) error {
			if why := installKeep(all, targets, env, true); why != "" {
				fmt.Fprintf(w, "    kept %s: %s\n", stateDir, why)
				return nil
			}
			held, err := registry.New(stateDir).HeldAgents()
			if err != nil {
				return err
			}
			if len(held) > 0 {
				return fmt.Errorf("running shims hold agents %s in %s; end those agent sessions, then run uninstall --purge again", strings.Join(held, ", "), stateDir)
			}
			if running, err := remote.GatewayLockHeld(stateDir); err != nil {
				return err
			} else if running {
				return errors.New(gatewayRunningMsg(stateDir))
			}
			var peers []string
			if ps, err := remote.NewPeers(cfgDir).List(); err == nil {
				for _, p := range ps {
					peers = append(peers, p.Alias)
				}
			}
			if err := purgeState(stateDir); err != nil {
				return err
			}
			if err := os.RemoveAll(cfgDir); err != nil {
				return err
			}
			if len(peers) > 0 {
				fmt.Fprintf(w, "    unpair this host on: %s\n", strings.Join(peers, ", "))
			}
			return nil
		},
	})
}

// purgeState empties stateDir except the upgrade lock and its orphan marker:
// deleting the lock file lets a shim holding the old inode and a new process
// both hold the lock.
func purgeState(stateDir string) error {
	fi, err := os.Lstat(stateDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return os.Remove(stateDir)
	}
	es, err := os.ReadDir(stateDir)
	if err != nil {
		return err
	}
	keep := map[string]bool{
		filepath.Base(upgrade.LockPath(stateDir)):  true,
		filepath.Base(upgrade.ChildPath(stateDir)): true,
	}
	for _, e := range es {
		if keep[e.Name()] {
			continue
		}
		if err := os.RemoveAll(filepath.Join(stateDir, e.Name())); err != nil {
			return err
		}
	}
	return nil
}

func installConfirm(r *bufio.Reader, w io.Writer) bool {
	fmt.Fprint(w, "  apply? [y/N] ")
	line, _ := r.ReadString('\n')
	a := strings.ToLower(strings.TrimSpace(line))
	return a == "y" || a == "yes"
}

func installIndent(s string) string {
	if s == "" {
		return ""
	}
	return "    " + strings.ReplaceAll(strings.TrimRight(s, "\n"), "\n", "\n    ")
}

var installExecutable = os.Executable

// installBinary copies src to dst through a temp file renamed over dst, so a
// process running the old dst keeps its inode: writing a running binary in
// place fails with ETXTBSY on Linux and gets a signed binary killed on macOS.
func installBinary(src, dst string) (skipped bool, err error) {
	src, err = filepath.EvalSymlinks(src)
	if err != nil {
		return false, err
	}
	si, err := os.Stat(src)
	if err != nil {
		return false, err
	}
	if di, err := os.Stat(dst); err == nil {
		if os.SameFile(si, di) {
			return true, nil
		}
		if di.Mode().IsRegular() && di.Mode().Perm() == 0o755 && di.Size() == si.Size() && sameBytes(src, dst) {
			return true, nil
		}
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return false, err
	}
	in, err := os.Open(src)
	if err != nil {
		return false, err
	}
	defer in.Close()
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".crosstalk-*")
	if err != nil {
		return false, err
	}
	defer os.Remove(tmp.Name())
	_, err = io.Copy(tmp, in)
	if err == nil {
		err = tmp.Chmod(0o755)
	}
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), dst)
	}
	return false, err
}

func sameBytes(a, b string) bool {
	x, err1 := os.ReadFile(a)
	y, err2 := os.ReadFile(b)
	return err1 == nil && err2 == nil && bytes.Equal(x, y)
}

// installHomebrew reports whether exe is a Homebrew keg binary
// (<prefix>/Cellar/crosstalk/<version>/bin/crosstalk), with bin the
// <prefix>/bin/crosstalk Homebrew links to it and linked that the link
// resolves to the same file.
func installHomebrew(exe string) (bin string, linked, ok bool) {
	exe, err := filepath.EvalSymlinks(exe)
	if err != nil || filepath.Base(exe) != "crosstalk" {
		return "", false, false
	}
	keg := filepath.Dir(exe)
	cellar := filepath.Dir(filepath.Dir(filepath.Dir(keg)))
	if filepath.Base(keg) != "bin" || filepath.Base(filepath.Dir(filepath.Dir(keg))) != "crosstalk" || filepath.Base(cellar) != "Cellar" {
		return "", false, false
	}
	bin = filepath.Join(filepath.Dir(cellar), "bin", "crosstalk")
	a, err1 := os.Stat(exe)
	b, err2 := os.Stat(bin)
	return bin, err1 == nil && err2 == nil && os.SameFile(a, b), true
}

func installBinaryStep(bin string, brew bool) harness.Step {
	if brew {
		return harness.Step{
			Title:  "binary",
			Change: fmt.Sprintf("use Homebrew's %s (no copy)", bin),
			Apply:  func(context.Context) error { return nil },
		}
	}
	src, err := installExecutable()
	if err == nil {
		src, err = filepath.EvalSymlinks(src)
	}
	return harness.Step{
		Title:  "binary",
		Change: fmt.Sprintf("copy %s to %s (mode 0755); the source is left in place", src, bin),
		Apply: func(context.Context) error {
			if err != nil {
				return err
			}
			_, err := installBinary(src, bin)
			return err
		},
	}
}

var installTools = []string{"list_agents", "send_message", "reply", "ask", "receive_message", "claim", "release"}

// installHandshake starts command with args, the caller's environment plus
// env, runs initialize and tools/list, and closes stdin. No tools/call is
// sent, so no agent registers.
func installHandshake(ctx context.Context, command string, args, env []string) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, command, args...)
	cmd.Env = append(append(os.Environ(), env...), harness.OffEnv+"=1")
	c := mcp.NewClient(&mcp.Implementation{Name: "crosstalk-install", Version: mcpserver.Version}, nil)
	s, err := c.Connect(ctx, &mcp.CommandTransport{Command: cmd}, nil)
	if err != nil {
		return fmt.Errorf("%s %s: %w", command, strings.Join(args, " "), err)
	}
	defer s.Close()
	if v := s.InitializeResult().ServerInfo.Version; v != mcpserver.Version {
		return fmt.Errorf("server version %s, want %s", v, mcpserver.Version)
	}
	lt, err := s.ListTools(ctx, nil)
	if err != nil {
		return err
	}
	var names []string
	for _, t := range lt.Tools {
		names = append(names, t.Name)
	}
	for _, n := range installTools {
		if !slices.Contains(names, n) {
			return fmt.Errorf("tools %v lack %s", names, n)
		}
	}
	return nil
}

func installPathCheck(bin string) harness.CheckResult {
	r := harness.CheckResult{ID: "K7", WarnOnly: true}
	sh := os.Getenv("SHELL")
	if sh == "" {
		sh = "/bin/sh"
	}
	out, _ := exec.Command(sh, "-lc", "command -v crosstalk").Output()
	got := strings.TrimSpace(string(out))
	switch {
	case got == bin:
		r.OK, r.Detail = true, "a login shell finds "+bin
	case got == "":
		r.Detail = "a login shell does not find crosstalk; only needed for typing crosstalk send (install --path adds it)"
	default:
		r.Detail = "a login shell finds " + got + ", not " + bin
	}
	return r
}

// installReport prints one line per check and reports whether any check
// that is not a warning failed.
func installReport(w io.Writer, who string, rs []harness.CheckResult) (failed bool) {
	for _, r := range rs {
		st := "PASS"
		switch {
		case r.OK:
		case r.WarnOnly:
			st = "WARN"
		default:
			st, failed = "FAIL", true
		}
		fmt.Fprintf(w, "%s %s %s %s\n", r.ID, who, st, r.Detail)
	}
	return failed
}

// installChecks runs every target's checks; with skip, a target with no
// CrossTalk setup at all is skipped instead of failing its checks.
func installChecks(ctx context.Context, w io.Writer, targets []installTarget, env harness.InstallEnv, skip bool) bool {
	fmt.Fprintln(w, "== checks")
	failed := false
	for _, t := range targets {
		if skip {
			if ok, err := t.in.SetUp(env); !ok && err == nil {
				fmt.Fprintf(w, "%s: not set up, skipped\n", t.name)
				continue
			}
		}
		if installReport(w, t.name, t.in.Checks(ctx, env)) {
			failed = true
		}
	}
	if installReport(w, "crosstalk", []harness.CheckResult{installPathCheck(env.Bin)}) {
		failed = true
	}
	if installReport(w, "crosstalk", installRemoteChecks(env.Home, env.Bin)) {
		failed = true
	}
	if installReport(w, "crosstalk", []harness.CheckResult{installSockPathCheck(env.Home)}) {
		failed = true
	}
	if installReport(w, "crosstalk", installShimChecks(env.Bin)) {
		failed = true
	}
	return failed
}

// installPathFiles are the shell startup files the PATH step edits on goos.
// Both a login and a non-login shell must see the bin dir.
func installPathFiles(goos, home string) []string {
	switch goos {
	case "darwin":
		return []string{filepath.Join(home, ".zprofile"), filepath.Join(home, ".zshenv")}
	case "linux":
		return []string{filepath.Join(home, ".profile"), filepath.Join(home, ".bashrc")}
	}
	return nil
}

func installPathLine(binDir string) string {
	return `export PATH="` + binDir + `:$PATH" # crosstalk`
}

func installAddPath(files []string, line string) error {
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		s := string(b)
		if slices.Contains(strings.Split(s, "\n"), line) {
			continue
		}
		if s != "" && !strings.HasSuffix(s, "\n") {
			s += "\n"
		}
		if err := harness.ReplaceFile(f, []byte(s+line+"\n")); err != nil {
			return err
		}
	}
	return nil
}

func installRemovePath(files []string, line string) error {
	for _, f := range files {
		b, err := os.ReadFile(f)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		lines := strings.Split(string(b), "\n")
		kept := slices.DeleteFunc(slices.Clone(lines), func(l string) bool { return l == line })
		if len(kept) == len(lines) {
			continue
		}
		rest := strings.Join(kept, "\n")
		if strings.TrimSpace(rest) == "" {
			if err := os.Remove(f); err != nil {
				return err
			}
			continue
		}
		if err := harness.ReplaceFile(f, []byte(rest)); err != nil {
			return err
		}
	}
	return nil
}

// installOnLoginPath reports that a login shell already has binDir on PATH.
func installOnLoginPath(binDir string) bool {
	sh := os.Getenv("SHELL")
	if sh == "" {
		sh = "/bin/sh"
	}
	out, err := exec.Command(sh, "-lc", `printf %s "$PATH"`).Output()
	return err == nil && slices.Contains(filepath.SplitList(string(out)), binDir)
}

func installPathStep(binDir string, files []string) harness.Step {
	line := installPathLine(binDir)
	return harness.Step{
		Title:  "PATH (optional, only for typing crosstalk send)",
		Change: "append " + line + " to " + strings.Join(files, " and "),
		Apply: func(context.Context) error {
			return installAddPath(files, line)
		},
	}
}
