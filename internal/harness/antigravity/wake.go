package antigravity

import (
	"encoding/json"
	"log/slog"
	"time"

	"github.com/GoodOlClint/crosstalk/internal/adapter"
	"github.com/GoodOlClint/crosstalk/internal/msg"
	"golang.org/x/sys/unix"
)

const (
	wakeFileName        = ".crosstalk-wake"
	waitLockName        = ".crosstalk-wait.lock"
	waitRunName         = ".crosstalk-wait-run"
	waitStateName       = ".crosstalk-wait-state"
	waitNudgeName       = ".crosstalk-wait-nudge"
	maxScratchFileBytes = 4 << 10
)

type wakeDoc struct {
	Owner   string `json:"owner"`
	WakeSeq uint64 `json:"wake_seq"`
	AckSeq  uint64 `json:"ack_seq"`
}

type waitState struct {
	Owner     string `json:"owner"`
	LastWoken uint64 `json:"last_woken"`
}

type waitNudge struct {
	HostPID   int       `json:"host_pid"`
	HostStart time.Time `json:"host_start"`
	RunID     string    `json:"run_id"`
}

var (
	// writeWakeFn writes the wake signal file; swapped only in unit tests for
	// fault-injection coverage of retry recovery.
	writeWakeFn      = writeWakeDoc
	wakeRetryInitial = 250 * time.Millisecond
	wakeRetryMax     = 5 * time.Second
)

func wakeEligible(m msg.Message, d adapter.Delivery) bool {
	return stopEligible(m, d) && !d.SenderRemote
}

func hasStopOnlyEligible(mk *marker) bool {
	for id := range mk.eligible {
		if _, isLocalWake := mk.wakeIDs[id]; !isLocalWake {
			return true
		}
	}
	return false
}

func writeWakeDoc(artifactsDir string, doc wakeDoc) error {
	dirFD, err := openScratchDir(artifactsDir)
	if err != nil {
		return err
	}
	defer unix.Close(dirFD)
	data, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	return writeFileAtomicAt(dirFD, wakeFileName, append(data, '\n'))
}

func readWakeDocAt(dirFD int) (wakeDoc, bool) {
	data, err := readRegularFileAt(dirFD, wakeFileName, maxScratchFileBytes)
	if err != nil {
		return wakeDoc{}, false
	}
	var doc wakeDoc
	if json.Unmarshal(data, &doc) != nil || !msg.IsUUIDv7(doc.Owner) {
		return wakeDoc{}, false
	}
	return doc, true
}

func readWaitStateAt(dirFD int) (waitState, bool) {
	data, err := readRegularFileAt(dirFD, waitStateName, maxScratchFileBytes)
	if err != nil {
		return waitState{}, false
	}
	var st waitState
	if json.Unmarshal(data, &st) != nil || !msg.IsUUIDv7(st.Owner) {
		return waitState{}, false
	}
	return st, true
}

func readWaitState(artifactsDir string) (waitState, bool) {
	dirFD, err := openScratchDir(artifactsDir)
	if err != nil {
		return waitState{}, false
	}
	defer unix.Close(dirFD)
	return readWaitStateAt(dirFD)
}

func writeWaitStateAt(dirFD int, st waitState) error {
	data, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return writeFileAtomicAt(dirFD, waitStateName, append(data, '\n'))
}

func readWaitRunAt(dirFD int) string {
	data, err := readRegularFileAt(dirFD, waitRunName, maxScratchFileBytes)
	if err != nil {
		return ""
	}
	var s string
	if json.Unmarshal(data, &s) != nil || !msg.IsUUIDv7(s) {
		return ""
	}
	return s
}

func writeWaitRunAt(dirFD int, runID string) error {
	data, err := json.Marshal(runID)
	if err != nil {
		return err
	}
	return writeFileAtomicAt(dirFD, waitRunName, append(data, '\n'))
}

func readWaitNudgeAt(dirFD int) (waitNudge, bool) {
	data, err := readRegularFileAt(dirFD, waitNudgeName, maxScratchFileBytes)
	if err != nil {
		return waitNudge{}, false
	}
	var n waitNudge
	if json.Unmarshal(data, &n) != nil || n.HostPID <= 0 || n.HostStart.IsZero() {
		return waitNudge{}, false
	}
	return n, true
}

func writeWaitNudgeAt(dirFD int, n waitNudge) error {
	data, err := json.Marshal(n)
	if err != nil {
		return err
	}
	return writeFileAtomicAt(dirFD, waitNudgeName, append(data, '\n'))
}

// publishWake writes the latest authoritative wake snapshot for ref under
// h.mu. Transient write failures are retried with bounded exponential backoff
// until publication succeeds or CloseMailbox retires m.
func (h *Harness) publishWake(ref string, m *marker) {
	artifactsDir := h.artifacts[ref]
	if artifactsDir == "" {
		return
	}
	doc := wakeDoc{Owner: m.Owner, WakeSeq: m.wakeSeq, AckSeq: m.wakeAckSeq}
	if err := writeWakeFn(artifactsDir, doc); err == nil {
		m.wakeBackoff = 0
		if m.wakeRetry != nil {
			m.wakeRetry.Stop()
			m.wakeRetry = nil
		}
		return
	} else {
		slog.Warn("antigravity: retrying wake file update", "error", err)
	}
	if m.wakeRetry != nil {
		return
	}
	delay := m.wakeBackoff
	if delay <= 0 {
		delay = wakeRetryInitial
	} else {
		delay *= 2
		if delay > wakeRetryMax {
			delay = wakeRetryMax
		}
	}
	m.wakeBackoff = delay
	m.wakeRetry = time.AfterFunc(delay, func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.mail[ref] == m {
			m.wakeRetry = nil
			h.publishWake(ref, m)
		}
	})
}
