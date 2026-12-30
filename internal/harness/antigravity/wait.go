package antigravity

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/GoodOlClint/crosstalk/internal/msg"
	"github.com/GoodOlClint/crosstalk/internal/ownerproof"
	"golang.org/x/sys/unix"
)

var (
	waitPollInterval = 200 * time.Millisecond
	hostProcFn       = func() (ownerproof.Proc, error) { return ownerproof.Info(os.Getppid()) }
	waitCmdFn        = defaultWaitCommand
)

func quoteShell(p string) string {
	return "'" + strings.ReplaceAll(p, "'", "'\\''") + "'"
}

func defaultWaitCommand() string {
	exe, err := os.Executable()
	if err != nil || exe == "" {
		return "crosstalk wait"
	}
	resolvedExe, err := filepath.EvalSymlinks(exe)
	if err != nil {
		resolvedExe = exe
	}
	if onPath, err := exec.LookPath("crosstalk"); err == nil {
		resolvedPath, err := filepath.EvalSymlinks(onPath)
		if err != nil {
			resolvedPath = onPath
		}
		if resolvedPath == resolvedExe {
			return "crosstalk wait"
		}
	}
	return quoteShell(exe) + " wait"
}

func wakeNotice(cmd string) string {
	return fmt.Sprintf(
		"CrossTalk: mail waiting. Call receive_message on crosstalk_crosstalk. Follow each entry's notice. If more is true, call again with after set to the last message_id. To answer, use reply with the message_id. Then re-arm `%s` in the background (run_command with WaitMsBeforeAsync 500, IsDaemon false, BypassSandbox false) before ending your turn.\n",
		cmd,
	)
}

func armReminderJSON(cmd string) string {
	text := fmt.Sprintf(
		"CrossTalk cold wake is enabled for this session. Start `%s` in the background via run_command (WaitMsBeforeAsync: 500, IsDaemon: false, BypassSandbox: false) alongside handling the user's request. Do not wait for it; once backgrounded, finish your turn normally. Whenever it later exits with a CrossTalk wake notice, call receive_message on crosstalk_crosstalk and re-arm `%s` in the background before ending your turn.",
		cmd, cmd,
	)
	type sysMsg struct {
		SystemMessage string `json:"systemMessage"`
	}
	type step struct {
		SystemMessage sysMsg `json:"systemMessage"`
	}
	type payload struct {
		InjectSteps []step `json:"injectSteps"`
	}
	b, _ := json.Marshal(payload{InjectSteps: []step{{SystemMessage: sysMsg{SystemMessage: text}}}})
	return string(b)
}

// Wait blocks silently inside an Antigravity root session until a verified
// local peer message advances <artifacts_dir>/scratch/.crosstalk-wake, then
// prints a fixed literal wake notice and exits 0 so Antigravity wakes the idle
// session.
func Wait(ctx context.Context, stdout, stderr io.Writer) int {
	sigCtx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	return waitWithEnv(sigCtx, os.Getenv, stdout, stderr)
}

func waitWithEnv(ctx context.Context, getenv func(string) string, stdout, stderr io.Writer) int {
	convID := getenv("ANTIGRAVITY_CONVERSATION_ID")
	rootID := getenv("ANTIGRAVITY_ROOT_CONVERSATION_ID")
	appData := getenv("ANTIGRAVITY_APP_DATA_DIR")
	if convID == "" || rootID == "" || appData == "" {
		fmt.Fprintln(stderr, "crosstalk wait: must run inside an Antigravity session (missing ANTIGRAVITY_* environment)")
		return 2
	}
	if !validID(convID) || !validID(rootID) || !filepath.IsAbs(appData) || filepath.Clean(appData) != appData {
		fmt.Fprintln(stderr, "crosstalk wait: invalid Antigravity environment")
		return 2
	}
	if convID != rootID {
		fmt.Fprintln(stdout, "CrossTalk: crosstalk wait only runs in root conversations, not subagents.")
		return 0
	}

	artifactsDir := filepath.Join(appData, "brain", rootID)
	dirFD, err := openScratchDir(artifactsDir)
	if err != nil {
		fmt.Fprintf(stderr, "crosstalk wait: cannot open scratch directory: %v\n", err)
		return 1
	}
	defer unix.Close(dirFD)

	lockFD, err := openLockFileAt(dirFD, waitLockName)
	if err != nil {
		if errors.Is(err, unix.EWOULDBLOCK) || errors.Is(err, unix.EAGAIN) {
			fmt.Fprintln(stdout, "CrossTalk: background waiter is already running for this conversation.")
			return 0
		}
		fmt.Fprintf(stderr, "crosstalk wait: cannot lock waiter: %v\n", err)
		return 1
	}
	defer unix.Close(lockFD)

	if err := writeWaitRunAt(dirFD, msg.NewUUIDv7()); err != nil {
		fmt.Fprintf(stderr, "crosstalk wait: cannot record waiter run: %v\n", err)
		return 1
	}

	state, _ := readWaitStateAt(dirFD)
	checkWake := func() bool {
		doc, ok := readWakeDocAt(dirFD)
		if !ok || doc.WakeSeq == 0 {
			return false
		}
		baseline := doc.AckSeq
		if state.Owner == doc.Owner && state.LastWoken > baseline {
			baseline = state.LastWoken
		}
		if doc.WakeSeq <= baseline {
			return false
		}
		state = waitState{Owner: doc.Owner, LastWoken: doc.WakeSeq}
		_ = writeWaitStateAt(dirFD, state)
		io.WriteString(stdout, wakeNotice(waitCmdFn()))
		return true
	}

	if checkWake() {
		return 0
	}

	lastStat, err := statRegularFileAt(dirFD, wakeFileName)
	hasStat := err == nil
	startPPID := os.Getppid()

	tick := time.NewTicker(waitPollInterval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return 0
		case <-tick.C:
			if startPPID > 1 && os.Getppid() != startPPID {
				return 0
			}
			st, err := statRegularFileAt(dirFD, wakeFileName)
			if err != nil {
				continue
			}
			if !hasStat || st != lastStat {
				lastStat = st
				hasStat = true
				if checkWake() {
					return 0
				}
			}
		}
	}
}

type sessionStartEvent struct {
	HookEventName, ConversationID, RootConversationID, ArtifactDirectoryPath string
}

func (e sessionStartEvent) valid() bool {
	return e.HookEventName == "SessionStart" &&
		e.ConversationID == e.RootConversationID &&
		valid(e.RootConversationID, e.ConversationID, e.ArtifactDirectoryPath)
}

func waiterLockedAt(dirFD int) bool {
	fd, err := openLockFileAt(dirFD, waitLockName)
	if err == nil {
		unix.Close(fd)
		return false
	}
	return true
}

func shouldArmSessionStart(in io.Reader) bool {
	const maxInput = 64 << 10
	data, err := io.ReadAll(io.LimitReader(in, maxInput+1))
	if err != nil || len(data) > maxInput {
		return false
	}
	var event sessionStartEvent
	if json.Unmarshal(data, &event) != nil || !event.valid() {
		return false
	}
	dirFD, err := openScratchDir(event.ArtifactDirectoryPath)
	if err != nil {
		return false
	}
	defer unix.Close(dirFD)
	if waiterLockedAt(dirFD) {
		return false
	}
	host, err := hostProcFn()
	if err != nil || host.PID <= 0 || host.Start.IsZero() {
		return false
	}
	nudge := waitNudge{HostPID: host.PID, HostStart: host.Start, RunID: readWaitRunAt(dirFD)}
	return writeWaitNudgeAt(dirFD, nudge) == nil
}

func shouldArmWakeCheck(in io.Reader) bool {
	const maxInput = 64 << 10
	data, err := io.ReadAll(io.LimitReader(in, maxInput+1))
	if err != nil || len(data) > maxInput {
		return false
	}
	var event invocation
	if json.Unmarshal(data, &event) != nil || !event.valid() || event.HookEventName != "PreInvocation" || *event.InvocationNum != 0 {
		return false
	}
	dirFD, err := openScratchDir(event.ArtifactDirectoryPath)
	if err != nil {
		return false
	}
	defer unix.Close(dirFD)
	if waiterLockedAt(dirFD) {
		return false
	}
	host, err := hostProcFn()
	if err != nil || host.PID <= 0 || host.Start.IsZero() {
		return false
	}
	runID := readWaitRunAt(dirFD)
	if prev, ok := readWaitNudgeAt(dirFD); ok && prev.HostPID == host.PID && prev.HostStart.Equal(host.Start) && prev.RunID == runID {
		return false
	}
	nudge := waitNudge{HostPID: host.PID, HostStart: host.Start, RunID: runID}
	return writeWaitNudgeAt(dirFD, nudge) == nil
}

func runArmHook(check func() bool, out io.Writer) int {
	result := make(chan bool, 1)
	go func() {
		defer func() {
			if recover() != nil {
				result <- false
			}
		}()
		result <- check()
	}()
	text := "{}"
	select {
	case yes := <-result:
		if yes {
			text = armReminderJSON(waitCmdFn())
		}
	case <-time.After(150 * time.Millisecond):
	}
	io.WriteString(out, text+"\n")
	return 0
}

// SessionStartHook handles Antigravity's SessionStart hook when --cold-wake is
// installed, instructing the top-level agent to launch crosstalk wait.
func SessionStartHook(in io.Reader, out io.Writer) int {
	return runArmHook(func() bool { return shouldArmSessionStart(in) }, out)
}

// WakeCheckHook handles Antigravity's PreInvocation hook when --cold-wake is
// installed, nudging once on invocationNum 0 if no live waiter is running and
// the host process or last waiter run changed since the prior nudge.
func WakeCheckHook(in io.Reader, out io.Writer) int {
	return runArmHook(func() bool { return shouldArmWakeCheck(in) }, out)
}
