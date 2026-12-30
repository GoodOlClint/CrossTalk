package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/GoodOlClint/crosstalk/internal/registry"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const root = "11111111-1111-4111-8111-111111111111"
const child = "22222222-2222-4222-8222-222222222222"
const other = "33333333-3333-4333-8333-333333333333"
const brain = "/example/.gemini/antigravity-cli/brain/"

func check(err error) {
	if err != nil {
		panic(err)
	}
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "--version" {
		if gate := os.Getenv("FAKEAGY_VERSION_GATE"); gate != "" {
			f, err := os.Open(gate)
			check(err)
			var status [1]byte
			_, err = io.ReadFull(f, status[:])
			check(err)
			check(f.Close())
			if status[0] == 0 {
				os.Exit(1)
			}
		}
		fmt.Println("1.6.6")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	bin := os.Getenv("FAKEAGY_BIN")
	if bin == "" {
		panic("FAKEAGY_BIN is required")
	}
	rejected := len(os.Args) > 1 && (os.Args[1] == "--server" || os.Args[1] == "acp" || (runtime.GOOS != "darwin" && slices.Contains(os.Args[1:], "server")))
	dir, err := registry.DefaultDir()
	check(err)
	reg := registry.New(dir)
	var shim *os.Process
	connect := func() *mcp.ClientSession {
		cmd := exec.CommandContext(ctx, bin, "mcp")
		cmd.Stderr = os.Stderr
		cs, err := mcp.NewClient(&mcp.Implementation{Name: "antigravity-client", Version: "v1.0.0"}, nil).Connect(ctx, &mcp.CommandTransport{Command: cmd}, nil)
		check(err)
		shim = cmd.Process
		return cs
	}
	cs := connect()
	call := func(current, tool string, args map[string]any, fail bool) string {
		meta := mcp.Meta{"antigravity.google/root_conversation_id": root, "antigravity.google/conversation_id": current, "antigravity.google/artifacts_dir": brain + current}
		if current == other {
			meta["antigravity.google/root_conversation_id"] = other
		}
		result, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args, Meta: meta})
		check(err)
		body, err := json.Marshal(result.StructuredContent)
		check(err)
		if result.IsError != fail {
			panic(tool + ": " + string(body))
		}
		return string(body)
	}
	invokeNum := func(id, event string, num int, want bool) {
		cmd := exec.CommandContext(ctx, bin, "hook", "antigravity", "invocation")
		parent := root
		if id == other {
			parent = id
		}
		input, err := json.Marshal(map[string]any{"conversationId": id, "rootConversationId": parent, "artifactDirectoryPath": brain + id, "hookEventName": event, "invocationNum": num, "cwd": "/projects/fixture"})
		check(err)
		cmd.Stdin = strings.NewReader(string(input))
		out, err := cmd.Output()
		check(err)
		if want && (!strings.Contains(string(out), "crosstalk_crosstalk") || strings.Contains(string(out), "private")) || !want && strings.TrimSpace(string(out)) != "{}" {
			panic("unexpected hook " + string(out))
		}
	}
	invoke := func(id, event string, want bool) { invokeNum(id, event, 0, want) }
	stopHook := func(id string, want bool) {
		cmd := exec.CommandContext(ctx, bin, "hook", "antigravity", "stop")
		parent := root
		if id == other {
			parent = id
		}
		input, err := json.Marshal(map[string]any{
			"conversationId":        id,
			"rootConversationId":    parent,
			"artifactDirectoryPath": brain + id,
			"hookEventName":         "Stop",
			"executionNum":          0,
			"continuationActive":    false,
			"fullyIdle":             true,
			"terminationReason":     "NO_TOOL_CALL",
			"error":                 "",
		})
		check(err)
		cmd.Stdin = strings.NewReader(string(input))
		out, err := cmd.Output()
		check(err)
		if want && (!strings.Contains(string(out), `"decision":"continue"`) || !strings.Contains(string(out), "crosstalk_crosstalk")) || !want && strings.TrimSpace(string(out)) != "{}" {
			panic("unexpected stop hook " + string(out))
		}
	}
	hook := func(id string, want bool) { invoke(id, "PreInvocation", want) }
	empty := map[string]any{}
	hook(child, false)
	call(child, "list_agents", empty, false)
	call(child, "receive_message", empty, true)
	call(child, "reply", map[string]any{"message_id": "m", "text": "x"}, true)
	ds, err := reg.List()
	check(err)
	if len(ds) != 0 {
		panic("nested registration")
	}
	invoke(root, "PostInvocation", false)
	if rejected {
		call(root, "receive_message", empty, true)
		if ds, err := reg.List(); err != nil || len(ds) != 0 {
			panic("registered rejected host")
		}
		check(cs.Close())
		return
	}
	ds, err = reg.List()
	check(err)
	if len(ds) != 1 || ds[0].Harness != "antigravity" || ds[0].Cwd != "/projects/fixture" || !strings.HasPrefix(ds[0].Name, "antigravity-fixture-") {
		panic("missing automatic project registration")
	}
	if !strings.Contains(call(root, "list_agents", empty, false), `"delivery_mode":"mailbox"`) {
		panic("missing mailbox delivery mode")
	}
	hook(root, false)
	// The host itself would be recognized as a native self-reply.
	out, err := exec.CommandContext(ctx, bin, "send", ds[0].AgentID, "private test body").CombinedOutput()
	if !strings.Contains(string(out), `"state":"mailboxed"`) {
		panic(fmt.Sprintf("send %v: %s", err, out))
	}
	// Local CLI send (PrincipalLocalUser) must NOT trigger Stop continuation.
	stopHook(root, false)
	hook(child, false)
	invoke(root, "PostInvocation", false)
	hook(root, true)
	finished := make(chan struct{})
	go func() {
		hook(other, false)
		close(finished)
	}()
	call(other, "list_agents", empty, false)
	<-finished
	if both, err := reg.List(); err != nil || len(both) != 2 {
		panic("hook and tool did not converge on one new agent")
	}
	if strings.Contains(call(other, "receive_message", empty, false), "private") {
		panic("another root read pending mail")
	}
	check(cs.Close())
	hook(root, false)
	cs = connect()
	hook(root, true)
	call(child, "receive_message", empty, true)
	if body := call(root, "receive_message", empty, false); !strings.Contains(body, "private test body") || !strings.Contains(body, "notice") || strings.Contains(body, "possibly_seen") {
		panic("missed original: " + body)
	}
	hook(root, false)
	if !strings.Contains(call(root, "receive_message", empty, false), "possibly_seen") {
		panic("missing redelivery")
	}
	if strings.Contains(call(root, "receive_message", empty, false), "private") {
		panic("returned after confirmation")
	}
	var ask struct {
		ID    string `json:"message_id"`
		State string
	}
	check(json.Unmarshal([]byte(call(other, "ask", map[string]any{"to": ds[0].AgentID, "text": "verified question"}, false)), &ask))
	if ask.ID == "" || ask.State != "mailboxed" {
		panic("ask not mailboxed: " + ask.State)
	}
	// Direct verified peer ask triggers Stop continuation once (never for child),
	// and suppresses a duplicate PreInvocation(1) reminder immediately after.
	stopHook(child, false)
	stopHook(root, true)
	stopHook(root, false)
	invokeNum(root, "PreInvocation", 1, false)
	hook(root, true)
	if body := call(root, "receive_message", empty, false); !strings.Contains(body, "verified question") || !strings.Contains(body, "teammate") {
		panic(body)
	}
	stopHook(root, false)
	// A crash after marking the pull can lose the result before the model reads it.
	check(shim.Kill())
	_ = cs.Close()
	if out, err := exec.CommandContext(ctx, bin, "send", ds[0].AgentID, "closed target").CombinedOutput(); err == nil || !strings.Contains(string(out), "no CrossTalk agent") {
		panic(fmt.Sprintf("stale agent after crash: %v %s", err, out))
	}
	cs = connect()
	call(other, "list_agents", empty, false)
	hook(root, false)
	if body := call(root, "receive_message", empty, false); !strings.Contains(body, ask.ID) || !strings.Contains(body, "possibly_seen") || !strings.Contains(body, "verified question") {
		panic("lost interrupted pull: " + body)
	}
	reply := map[string]any{"message_id": ask.ID, "text": "verified reply"}
	call(child, "reply", reply, true)
	call(root, "reply", reply, false)
	if body := call(other, "receive_message", empty, false); !strings.Contains(body, "verified reply") || !strings.Contains(body, ask.ID) {
		panic(body)
	}
	check(cs.Close())

	// A version probe blocked until after hook exit must still finish the claim.
	gate := filepath.Join(dir, "version.fifo")
	check(syscall.Mkfifo(gate, 0600))
	f, err := os.OpenFile(gate, os.O_RDWR, 0)
	check(err)
	defer f.Close()
	check(os.Setenv("FAKEAGY_VERSION_GATE", gate))
	cs = connect()
	_, err = f.Write([]byte{0, 1})
	check(err)
	call(root, "receive_message", empty, true)
	call(root, "receive_message", empty, false)
	check(cs.Close())

	cs = connect()
	start := time.Now()
	hook(root, false)
	if time.Since(start) > time.Second {
		panic("hook blocked on the version probe")
	}
	_, err = f.Write([]byte{1})
	check(err)
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	timeout := time.After(3 * time.Second)
	for {
		ds, err = reg.List()
		check(err)
		if len(ds) == 1 && ds[0].SessionRef == root {
			break
		}
		select {
		case <-tick.C:
		case <-timeout:
			panic("lost claim after hook timeout")
		}
	}
	check(cs.Close())
}
