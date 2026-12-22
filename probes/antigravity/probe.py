"""Local spike 26 probe. Run from a private scratch directory."""

import json
import os
from pathlib import Path
import secrets
import sys
import time


def record(source, event, fields):
    path = Path(__file__).with_name("events.jsonl")
    row = dict(t=time.time(), pid=os.getpid(), parent=os.getppid(),
               source=source, event=event, fields=fields)
    with path.open("a", encoding="utf-8") as out:
        out.write(json.dumps(row) + "\n")


def select(data, keys):
    return {key: data[key] for key in keys if key in data}


def page(count, size):
    messages = []
    for _ in range(count):
        end = secrets.token_hex(4)
        messages.append({"direction": "inbound", "state": "mailboxed",
                         "notice": "Synthetic test data only.", "text": "." * (size - 12) + "END=" + end})
    body = {"messages": messages}
    text = json.dumps(body, separators=(",", ":"))
    record("size", "page", {"bytes": len(text), "ends": [m["text"][-8:] for m in messages]})
    return {"structuredContent": body, "content": [{"type": "text", "text": text}]}


def serve(source):
    record(source, "start", {})
    for line in sys.stdin:
        request = json.loads(line)
        method = request.get("method")
        params = request.get("params", {})
        fields = select(params.get("_meta", {}), (
            "antigravity.google/root_conversation_id",
            "antigravity.google/conversation_id",
            "antigravity.google/artifacts_dir",
        ))
        if method == "initialize":
            fields["client"] = select(params.get("clientInfo", {}), ("name", "version"))
        record(source, method, fields)
        if "id" not in request:
            continue
        response = {"id": request["id"], "jsonrpc": "2.0"}
        if method == "initialize":
            response["result"] = {
                "protocolVersion": params["protocolVersion"],
                "capabilities": {"tools": {}},
                "serverInfo": {"name": "probe", "version": "1.0.0"},
            }
            if source == "size":
                response["result"]["instructions"] = Path(__file__).with_name("instructions.txt").read_text()
        elif method == "tools/list" and source == "size":
            response["result"] = {"tools": [{
                "name": "receive_message", "description": "Pull synthetic mailbox entries. No side effects.",
                "inputSchema": {"type": "object", "properties": {"limit": {"type": "integer"}}},
            }]}
        elif method == "tools/call" and source == "size" and params.get("name") == "receive_message":
            response["result"] = page(1, 20480) if params.get("arguments", {}).get("limit") == 1 else page(2, 3800)
        elif method == "tools/list":
            response["result"] = {"tools": [{
                "name": "probe_ping",
                "description": "Returns a fixed probe label locally.",
                "inputSchema": {"type": "object", "properties": {}, "additionalProperties": False},
            }]}
        elif method == "tools/call" and source != "size" and params.get("name") == "probe_ping":
            response["result"] = {"content": [{"type": "text", "text": "pong " + source}]}
        elif method == "ping":
            response["result"] = {}
        else:
            response["error"] = {"code": -32601, "message": "unknown method"}
        print(json.dumps(response), flush=True)
    record(source, "end", {})


if __name__ == "__main__":
    os.umask(0o077)
    source = sys.argv[1]
    if source in ("hook", "reminder"):
        payload = json.load(sys.stdin)
        record(source, payload.get("hookEventName"), select(payload, (
            "conversationId", "rootConversationId", "artifactDirectoryPath",
            "invocationNum", "executionNum", "continuationActive", "fullyIdle",
            "terminationReason",
        )))
        if (source == "reminder" and payload.get("hookEventName") == "PreInvocation"
                and payload.get("invocationNum") == 0 and payload.get("conversationId")
                and payload["conversationId"] == payload.get("rootConversationId")):
            pointer = "CrossTalk: message(s) waiting. Call the MCP tool receive_message on server crosstalk_crosstalk."
            print(json.dumps({"injectSteps": [{"systemMessage": {"systemMessage": pointer}}]}))
        else:
            print("{}")
    elif source in ("workspace", "global", "plugin", "size"):
        serve(source)
    else:
        sys.exit("expected hook, reminder, workspace, global, plugin or size")
