"""Exercise the diagnostic probe without launching Antigravity."""

import json
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile


def run(script, source, *frames):
    result = subprocess.run(
        [sys.executable, "-I", script, source], check=True, capture_output=True,
        input="".join(json.dumps(frame) + "\n" for frame in frames), text=True,
    )
    return [json.loads(line) for line in result.stdout.splitlines()]


with tempfile.TemporaryDirectory() as scratch:
    script = shutil.copy(Path(__file__).with_name("probe.py"), scratch)
    for label in ("plugin", "global", "workspace"):
        init, listing, call = run(script, label,
            {"id": 1, "method": "initialize", "params": {"protocolVersion": "2025-06-18"}},
            {"method": "notifications/initialized"},
            {"id": 2, "method": "tools/list"},
            {"id": 3, "method": "tools/call", "params": {
                "name": "probe_ping", "arguments": {"input": "omit-me"},
                "_meta": {"antigravity.google/conversation_id": "child", "other": "omit-me"},
            }},
        )
        assert init["result"]["protocolVersion"] == "2025-06-18"
        assert listing["result"]["tools"][0]["name"] == "probe_ping"
        assert call["result"]["content"][0]["text"] == "pong " + label
    assert run(script, "hook", {"hookEventName": "Stop", "conversationId": "child",
                                "rootConversationId": "root", "lastUserInput": "omit-me",
                                "continuationActive": False}) == [{}]
    log = Path(scratch, "events.jsonl")
    assert log.stat().st_mode & 0o077 == 0
    events = log.read_text()
    assert "omit-me" not in events
    rows = list(map(json.loads, events.splitlines()))
    assert rows[-1]["fields"] == {"conversationId": "child", "rootConversationId": "root",
                                  "continuationActive": False}
    assert [r["fields"] for r in rows if r["event"] == "tools/call"] == [
        {"antigravity.google/conversation_id": "child"}] * 3
    Path(scratch, "instructions.txt").write_text("test")
    init, listing, small, large = run(script, "size",
        {"id": 1, "method": "initialize", "params": {"protocolVersion": "2025-06-18"}},
        {"id": 2, "method": "tools/list"},
        {"id": 3, "method": "tools/call", "params": {"name": "receive_message"}},
        {"id": 4, "method": "tools/call", "params": {"name": "receive_message", "arguments": {"limit": 1}}},
    )
    assert init["result"]["instructions"] == "test"
    assert listing["result"]["tools"][0]["name"] == "receive_message"
    pages = [r["fields"] for r in map(json.loads, log.read_text().splitlines()) if r["event"] == "page"]
    assert len(pages) == 2
    for response, page, sizes in zip((small, large), pages, ([3800, 3800], [20480])):
        result = response["result"]
        text = result["content"][0]["text"]
        assert len(text.encode()) == page["bytes"] and json.loads(text) == result["structuredContent"]
        bodies = [m["text"] for m in json.loads(text)["messages"]]
        assert list(map(len, bodies)) == sizes
        assert [b[-8:] for b in bodies] == page["ends"]
    hook = dict(hookEventName="PreInvocation", rootConversationId="root", conversationId="root", invocationNum=0)
    reminder, = run(script, "reminder", hook)
    assert "receive_message" in reminder["injectSteps"][0]["systemMessage"]["systemMessage"]
    for change in (dict(conversationId="child"), dict(invocationNum=1), dict(hookEventName="Stop")):
        assert run(script, "reminder", hook | change) == [{}]
