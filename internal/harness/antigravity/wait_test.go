package antigravity

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/GoodOlClint/crosstalk/internal/msg"
	"github.com/GoodOlClint/crosstalk/internal/ownerproof"
	"github.com/google/uuid"
	"golang.org/x/sys/unix"
)

func TestWaitWakesOnLocalArrivalAndNoSpin(t *testing.T) {
	origPoll, origCmd := waitPollInterval, waitCmdFn
	waitPollInterval = 10 * time.Millisecond
	waitCmdFn = func() string { return "crosstalk wait" }
	t.Cleanup(func() {
		waitPollInterval = origPoll
		waitCmdFn = origCmd
	})

	rootID := uuid.NewString()
	appData, artDir := makeTestArtifactsDir(t, rootID)
	owner := msg.NewUUIDv7()
	if err := writeWakeDoc(artDir, wakeDoc{Owner: owner, WakeSeq: 0, AckSeq: 0}); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{
		"ANTIGRAVITY_CONVERSATION_ID":      rootID,
		"ANTIGRAVITY_ROOT_CONVERSATION_ID": rootID,
		"ANTIGRAVITY_APP_DATA_DIR":         appData,
	}

	var out, errBuf bytes.Buffer
	done := make(chan int, 1)
	go func() {
		done <- waitWithEnv(t.Context(), func(k string) string { return env[k] }, &out, &errBuf)
	}()

	// Wait briefly until waiter records its run_id (proving it holds the lock and is parked).
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(filepath.Join(artDir, "scratch", waitRunName)); err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := writeWakeDoc(artDir, wakeDoc{Owner: owner, WakeSeq: 1, AckSeq: 0}); err != nil {
		t.Fatal(err)
	}
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("wait exited %d: %s", code, errBuf.String())
		}
	case <-time.After(2 * time.Second):
		t.Fatal("wait did not wake on wake_seq 0->1")
	}
	if !strings.Contains(out.String(), "receive_message") || !strings.Contains(out.String(), "crosstalk wait") {
		t.Fatalf("unexpected wake notice: %q", out.String())
	}

	// Re-arming without pulling (wake_seq==1, ack_seq==0, last_woken==1) must NOT spin-wake.
	out.Reset()
	errBuf.Reset()
	ctx, cancel := context.WithTimeout(t.Context(), 80*time.Millisecond)
	defer cancel()
	if code := waitWithEnv(ctx, func(k string) string { return env[k] }, &out, &errBuf); code != 0 {
		t.Fatalf("second wait exited %d: %s", code, errBuf.String())
	}
	if out.Len() != 0 {
		t.Fatalf("wait spin-looped on already-woken seq: %q", out.String())
	}
}

func TestWaitGapRaceWakesImmediately(t *testing.T) {
	origCmd := waitCmdFn
	waitCmdFn = func() string { return "crosstalk wait" }
	t.Cleanup(func() { waitCmdFn = origCmd })

	rootID := uuid.NewString()
	appData, artDir := makeTestArtifactsDir(t, rootID)
	owner := msg.NewUUIDv7()
	dirFD, err := openScratchDir(artDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeWaitStateAt(dirFD, waitState{Owner: owner, LastWoken: 1}); err != nil {
		unix.Close(dirFD)
		t.Fatal(err)
	}
	unix.Close(dirFD)
	if err := writeWakeDoc(artDir, wakeDoc{Owner: owner, WakeSeq: 2, AckSeq: 1}); err != nil {
		t.Fatal(err)
	}

	env := map[string]string{
		"ANTIGRAVITY_CONVERSATION_ID":      rootID,
		"ANTIGRAVITY_ROOT_CONVERSATION_ID": rootID,
		"ANTIGRAVITY_APP_DATA_DIR":         appData,
	}
	var out, errBuf bytes.Buffer
	if code := waitWithEnv(t.Context(), func(k string) string { return env[k] }, &out, &errBuf); code != 0 {
		t.Fatalf("gap-race wait exited %d: %s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "receive_message") {
		t.Fatalf("gap-race wait did not wake immediately: %q", out.String())
	}
	st, ok := readWaitState(artDir)
	if !ok || st.LastWoken != 2 {
		t.Fatalf("wait state = %+v ok=%v, want last_woken=2", st, ok)
	}
}

func TestWaitSingleWaiterFlock(t *testing.T) {
	origPoll := waitPollInterval
	waitPollInterval = 10 * time.Millisecond
	t.Cleanup(func() { waitPollInterval = origPoll })

	rootID := uuid.NewString()
	appData, artDir := makeTestArtifactsDir(t, rootID)
	env := map[string]string{
		"ANTIGRAVITY_CONVERSATION_ID":      rootID,
		"ANTIGRAVITY_ROOT_CONVERSATION_ID": rootID,
		"ANTIGRAVITY_APP_DATA_DIR":         appData,
	}
	ctx1, cancel1 := context.WithCancel(t.Context())
	defer cancel1()
	var out1, err1 bytes.Buffer
	done1 := make(chan int, 1)
	go func() {
		done1 <- waitWithEnv(ctx1, func(k string) string { return env[k] }, &out1, &err1)
	}()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(filepath.Join(artDir, "scratch", waitRunName)); err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	var out2, err2 bytes.Buffer
	if code := waitWithEnv(t.Context(), func(k string) string { return env[k] }, &out2, &err2); code != 0 {
		t.Fatalf("second waiter exited %d: %s", code, err2.String())
	}
	if !strings.Contains(out2.String(), "already running") {
		t.Fatalf("second waiter output = %q, want already running", out2.String())
	}

	cancel1()
	if code := <-done1; code != 0 || out1.Len() != 0 {
		t.Fatalf("first waiter after cancel: code=%d out=%q err=%q", code, out1.String(), err1.String())
	}
}

func TestWaitEnvValidationAndSubagent(t *testing.T) {
	rootID := uuid.NewString()
	childID := uuid.NewString()
	appData, artDir := makeTestArtifactsDir(t, rootID)

	// Missing env -> exit 2.
	var out, errBuf bytes.Buffer
	if code := waitWithEnv(t.Context(), func(string) string { return "" }, &out, &errBuf); code != 2 {
		t.Fatalf("missing env code = %d, want 2", code)
	}
	// Malformed UUID -> exit 2.
	out.Reset()
	errBuf.Reset()
	badEnv := map[string]string{
		"ANTIGRAVITY_CONVERSATION_ID":      "not-a-uuid",
		"ANTIGRAVITY_ROOT_CONVERSATION_ID": rootID,
		"ANTIGRAVITY_APP_DATA_DIR":         appData,
	}
	if code := waitWithEnv(t.Context(), func(k string) string { return badEnv[k] }, &out, &errBuf); code != 2 {
		t.Fatalf("bad uuid code = %d, want 2", code)
	}
	// Nested subagent -> exit 0 synchronously without creating lock file.
	out.Reset()
	errBuf.Reset()
	subEnv := map[string]string{
		"ANTIGRAVITY_CONVERSATION_ID":      childID,
		"ANTIGRAVITY_ROOT_CONVERSATION_ID": rootID,
		"ANTIGRAVITY_APP_DATA_DIR":         appData,
	}
	if code := waitWithEnv(t.Context(), func(k string) string { return subEnv[k] }, &out, &errBuf); code != 0 {
		t.Fatalf("subagent code = %d, want 0", code)
	}
	if !strings.Contains(out.String(), "root conversations") {
		t.Fatalf("subagent stdout = %q", out.String())
	}
	if _, err := os.Stat(filepath.Join(artDir, "scratch", waitLockName)); !os.IsNotExist(err) {
		t.Fatalf("subagent touched parent scratch lock: %v", err)
	}
}

func TestColdWakeHooksLifecycle(t *testing.T) {
	origHost, origCmd := hostProcFn, waitCmdFn
	waitCmdFn = func() string { return "crosstalk wait" }
	curHost := ownerproof.Proc{PID: 4242, Start: time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)}
	hostProcFn = func() (ownerproof.Proc, error) { return curHost, nil }
	t.Cleanup(func() {
		hostProcFn = origHost
		waitCmdFn = origCmd
	})

	rootID := uuid.NewString()
	childID := uuid.NewString()
	appData, artDir := makeTestArtifactsDir(t, rootID)
	childArt := filepath.Join(appData, "brain", childID)
	if err := os.MkdirAll(childArt, 0700); err != nil {
		t.Fatal(err)
	}

	runSS := func(conv, root, art string) string {
		t.Helper()
		b, _ := json.Marshal(map[string]any{
			"hookEventName":         "SessionStart",
			"conversationId":        conv,
			"rootConversationId":    root,
			"artifactDirectoryPath": art,
		})
		var out bytes.Buffer
		if code := SessionStartHook(bytes.NewReader(b), &out); code != 0 {
			t.Fatalf("SessionStartHook code=%d", code)
		}
		return strings.TrimSpace(out.String())
	}
	runWC := func(conv, root, art string, inv int) string {
		t.Helper()
		b, _ := json.Marshal(map[string]any{
			"hookEventName":         "PreInvocation",
			"conversationId":        conv,
			"rootConversationId":    root,
			"artifactDirectoryPath": art,
			"invocationNum":         inv,
		})
		var out bytes.Buffer
		if code := WakeCheckHook(bytes.NewReader(b), &out); code != 0 {
			t.Fatalf("WakeCheckHook code=%d", code)
		}
		return strings.TrimSpace(out.String())
	}

	// Nested subagent SessionStart & PreInvocation stay silent.
	if got := runSS(childID, rootID, childArt); got != "{}" {
		t.Fatalf("nested SessionStart = %s, want {}", got)
	}
	if got := runWC(childID, rootID, childArt, 0); got != "{}" {
		t.Fatalf("nested WakeCheck = %s, want {}", got)
	}

	// Turn 1: SessionStart arms once; immediately following PreInvocation(0) must NOT duplicate.
	if got := runSS(rootID, rootID, artDir); !strings.Contains(got, `"injectSteps"`) || !strings.Contains(got, "crosstalk wait") {
		t.Fatalf("Turn 1 SessionStart = %s", got)
	}
	if got := runWC(rootID, rootID, artDir, 0); got != "{}" {
		t.Fatalf("Turn 1 WakeCheck duplicated SessionStart: %s", got)
	}
	// Turn 2+ if user declined (no waiter ran, same host): must NOT nag (including same-daemon shared-server resume).
	if got := runWC(rootID, rootID, artDir, 0); got != "{}" {
		t.Fatalf("declined Turn 2 WakeCheck nagged: %s", got)
	}
	// invocationNum > 0 is always silent.
	if got := runWC(rootID, rootID, artDir, 1); got != "{}" {
		t.Fatalf("inv=1 WakeCheck = %s, want {}", got)
	}

	// Standalone /resume (host PID/start changed): WakeCheck fires once, then stays silent.
	curHost = ownerproof.Proc{PID: 5353, Start: time.Date(2026, 12, 30, 12, 5, 0, 0, time.UTC)}
	if got := runWC(rootID, rootID, artDir, 0); !strings.Contains(got, `"injectSteps"`) {
		t.Fatalf("standalone resume WakeCheck = %s, want injectSteps", got)
	}
	if got := runWC(rootID, rootID, artDir, 0); got != "{}" {
		t.Fatalf("post-resume Turn 2 WakeCheck nagged: %s", got)
	}

	// Waiter actually starts -> holds lock -> WakeCheck silent; when waiter later exits/dies (same daemon!),
	// changed run_id causes WakeCheck to re-arm exactly once.
	dirFD, err := openScratchDir(artDir)
	if err != nil {
		t.Fatal(err)
	}
	lockFD, err := openLockFileAt(dirFD, waitLockName)
	if err != nil {
		unix.Close(dirFD)
		t.Fatal(err)
	}
	if err := writeWaitRunAt(dirFD, msg.NewUUIDv7()); err != nil {
		unix.Close(lockFD)
		unix.Close(dirFD)
		t.Fatal(err)
	}
	if got := runWC(rootID, rootID, artDir, 0); got != "{}" {
		unix.Close(lockFD)
		unix.Close(dirFD)
		t.Fatalf("WakeCheck fired while waiter held lock: %s", got)
	}
	// Simulate waiter exit / SIGKILL on tab close (lock released, run_id changed).
	unix.Close(lockFD)
	unix.Close(dirFD)
	if got := runWC(rootID, rootID, artDir, 0); !strings.Contains(got, `"injectSteps"`) {
		t.Fatalf("same-daemon resume after armed waiter died did not re-arm: %s", got)
	}
	if got := runWC(rootID, rootID, artDir, 0); got != "{}" {
		t.Fatalf("re-arm nudge repeated without new waiter run: %s", got)
	}
}
