package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/GoodOlClint/crosstalk/internal/harness"
	"github.com/GoodOlClint/crosstalk/internal/harness/antigravity"
	"github.com/GoodOlClint/crosstalk/internal/harness/pi"
	"github.com/GoodOlClint/crosstalk/internal/ownerproof"
)

// shimProc is a running `crosstalk mcp` process. Current reports that it
// runs the installed binary's file, not one an upgrade has since replaced.
type shimProc struct {
	PID, PPID  int
	ParentCmd  string
	ParentArgs []string
	ParentPPID int
	Current    bool
	Unknown    bool // the executable could not be identified; Current is false
}

// shimLister lists every running `crosstalk mcp` process, judged against the
// file at bin. Tests replace it so nothing reads the host's process table.
var shimLister = listShims

type shimParentKind int

const (
	parentDaemon shimParentKind = iota
	parentAppServer
	parentClaude
	parentOpenCode
	parentPi
	parentAntigravity
	parentAntigravityServer
	parentOther
)

// classifyShimParent names what started a shim from its parent's command:
// a Codex app-server whose own parent is init is the managed daemon (it
// outlives every session); any other app-server belongs to one session.
func classifyShimParent(cmd string, parentPPID int) shimParentKind {
	return classifyShimParentArgs(cmd, nil, parentPPID)
}

// classifyShimParentArgs prefers exact OS process argv (when available) so
// quoted arguments containing subcommand words cannot misclassify a host.
func classifyShimParentArgs(cmd string, parentArgs []string, parentPPID int) shimParentKind {
	if len(parentArgs) > 0 && filepath.Base(parentArgs[0]) == "antigravity" {
		if antigravity.IsSharedServerArgs(parentArgs) {
			return parentAntigravityServer
		}
		return parentAntigravity
	}
	f := strings.Fields(cmd)
	switch {
	case slices.Contains(f, "app-server") && len(f) > 0 && strings.Contains(filepath.Base(f[0]), "codex"):
		if parentPPID == 1 {
			return parentDaemon
		}
		return parentAppServer
	case len(f) > 0 && strings.Contains(strings.ToLower(filepath.Base(f[0])), "claude"):
		return parentClaude
	case len(f) > 0 && filepath.Base(f[0]) == "opencode" && len(f) > 2 && f[1] == "serve" && slices.Contains(f[2:], "--service"):
		return parentOpenCode
	case pi.IsPiCommand(cmd):
		return parentPi
	case len(f) > 0 && filepath.Base(f[0]) == "antigravity":
		if antigravity.IsSharedServerArgs(f) {
			return parentAntigravityServer
		}
		return parentAntigravity
	}
	return parentOther
}

// parseShimTable reads `ps -axo pid=,ppid=,command=` output.
// ponytail: a binary path with spaces in it is not recognised.
func parseShimTable(out string) []shimProc {
	type row struct {
		ppid int
		cmd  string
	}
	rows := map[int]row{}
	var pids []int
	for _, l := range strings.Split(out, "\n") {
		f := strings.Fields(l)
		if len(f) < 3 {
			continue
		}
		pid, err1 := strconv.Atoi(f[0])
		ppid, err2 := strconv.Atoi(f[1])
		if err1 != nil || err2 != nil {
			continue
		}
		rows[pid] = row{ppid, strings.Join(f[2:], " ")}
		pids = append(pids, pid)
	}
	var shims []shimProc
	for _, pid := range pids {
		r := rows[pid]
		f := strings.Fields(r.cmd)
		if len(f) < 2 || filepath.Base(f[0]) != "crosstalk" || f[1] != "mcp" {
			continue
		}
		par := rows[r.ppid]
		shims = append(shims, shimProc{PID: pid, PPID: r.ppid, ParentCmd: par.cmd, ParentPPID: par.ppid})
	}
	return shims
}

// fileID is a file's device and inode; an inode alone repeats across
// filesystems.
type fileID struct{ Dev, Ino uint64 }

// parseLsofFile returns the device and inode of the first txt entry (the
// executable) in `lsof -FiD` output.
func parseLsofFile(out string) (fileID, bool) {
	var id fileID
	txt, haveDev, haveIno := false, false, false
	for _, l := range strings.Split(out, "\n") {
		switch {
		case strings.HasPrefix(l, "f"):
			if haveDev && haveIno {
				return id, true
			}
			txt = l == "ftxt"
		case txt && strings.HasPrefix(l, "i"):
			n, err := strconv.ParseUint(l[1:], 10, 64)
			if err != nil {
				return fileID{}, false
			}
			id.Ino, haveIno = n, true
		case txt && strings.HasPrefix(l, "D"):
			n, err := strconv.ParseUint(strings.TrimPrefix(l[1:], "0x"), 16, 64)
			if err != nil {
				return fileID{}, false
			}
			id.Dev, haveDev = n, true
		}
	}
	return id, haveDev && haveIno
}

// procFile is the file pid executes: through /proc on Linux (it names the
// file even after a rename replaced it), through lsof on macOS, where ps
// shows only the path the process was started with.
var procFile = func(pid int) (fileID, bool) {
	if runtime.GOOS == "linux" {
		fi, err := os.Stat("/proc/" + strconv.Itoa(pid) + "/exe")
		if err != nil {
			return fileID{}, false
		}
		return idOf(fi)
	}
	out, err := exec.Command("lsof", "-a", "-p", strconv.Itoa(pid), "-d", "txt", "-FiD").Output()
	if err != nil && len(out) == 0 {
		return fileID{}, false
	}
	return parseLsofFile(string(out))
}

func idOf(fi os.FileInfo) (fileID, bool) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return fileID{}, false
	}
	return fileID{uint64(st.Dev), uint64(st.Ino)}, true
}

// procRunsBin reports whether pid executes the file at bin; known is false
// when the process or the file could not be inspected.
func procRunsBin(pid int, bin string) (runs, known bool) {
	fi, err := os.Stat(bin)
	if err != nil {
		return false, false
	}
	want, ok1 := idOf(fi)
	got, ok2 := procFile(pid)
	if !ok1 || !ok2 {
		return false, false
	}
	return got == want, true
}

func listShims(bin string) ([]shimProc, error) {
	if _, err := os.Stat(bin); err != nil {
		return nil, err
	}
	out, err := exec.Command("ps", "-axo", "pid=,ppid=,command=").Output()
	if err != nil {
		return nil, err
	}
	shims := parseShimTable(string(out))
	for i := range shims {
		runs, known := procRunsBin(shims[i].PID, bin)
		shims[i].Current, shims[i].Unknown = runs, !known
		if shims[i].PPID > 1 {
			if _, args, err := ownerproof.Args(shims[i].PPID); err == nil {
				shims[i].ParentArgs = args
			}
		}
	}
	return shims, nil
}

const newThreadsNote = "; tools added in this version appear only in threads started after the upgrade"

var shimGroupText = map[shimParentKind]struct{ who, fix string }{
	parentDaemon:            {"the managed Codex daemon", "run: codex app-server daemon restart (it interrupts running Codex turns); an app-server you started yourself whose launcher has exited looks the same, so for that one end it and start it again instead" + newThreadsNote},
	parentAppServer:         {"standalone Codex app-servers", "end each of those Codex sessions and start it again; its app-server then starts a new shim" + newThreadsNote},
	parentClaude:            {"Claude Code sessions", "restart each session (in Claude, /mcp and reconnect also works)"},
	parentOpenCode:          {"the OpenCode service", "restart the OpenCode service (opencode TUIs reconnect); it ends running turns"},
	parentPi:                {"Pi sessions", "run /reload in each Pi session"},
	parentAntigravity:       {"Antigravity CLI sessions", "restart each Antigravity CLI session"},
	parentAntigravityServer: {"the Antigravity shared CLI server", "run: agy server restart (it interrupts active turns)"},
	parentOther:             {"other parents", "restart the process that started each one"},
}

// installShimChecks is K11, warn-only: it lists running crosstalk mcp
// processes that still run a binary an upgrade replaced, by parent kind,
// with the restart for each. It signals no process. It says nothing when the
// process table cannot be read.
func installShimChecks(bin string) []harness.CheckResult {
	shims, err := shimLister(bin)
	if err != nil {
		return nil
	}
	groups := map[shimParentKind][]shimProc{}
	var unknown []string
	for _, s := range shims {
		if s.Unknown {
			unknown = append(unknown, strconv.Itoa(s.PID))
		} else if !s.Current {
			k := classifyShimParentArgs(s.ParentCmd, s.ParentArgs, s.ParentPPID)
			groups[k] = append(groups[k], s)
		}
	}
	var rs []harness.CheckResult
	if len(unknown) > 0 {
		rs = append(rs, harness.CheckResult{ID: "K11", WarnOnly: true, Detail: fmt.Sprintf(
			"could not tell which binary %d crosstalk mcp process(es) run (pids %s; lsof or /proc unavailable); restart them after an upgrade", len(unknown), capList(unknown))})
	}
	if len(groups) == 0 && len(rs) == 0 {
		return []harness.CheckResult{{ID: "K11", OK: true, WarnOnly: true, Detail: fmt.Sprintf("%d running crosstalk mcp process(es), all on %s", len(shims), bin)}}
	}
	for k := parentDaemon; k <= parentOther; k++ {
		g := groups[k]
		if len(g) == 0 {
			continue
		}
		t := shimGroupText[k]
		var pids, parents []string
		for _, s := range g {
			pids = append(pids, strconv.Itoa(s.PID))
			if p := strconv.Itoa(s.PPID); !slices.Contains(parents, p) {
				parents = append(parents, p)
			}
		}
		rs = append(rs, harness.CheckResult{ID: "K11", WarnOnly: true, Detail: fmt.Sprintf(
			"%d crosstalk mcp process(es) under %s still run a binary an upgrade replaced (pids %s; parent pids %s); %s",
			len(g), t.who, capList(pids), capList(parents), t.fix)})
	}
	return rs
}

func capList(s []string) string {
	if len(s) > 10 {
		return strings.Join(s[:10], ", ") + fmt.Sprintf(" and %d more", len(s)-10)
	}
	return strings.Join(s, ", ")
}
