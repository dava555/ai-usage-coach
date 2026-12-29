"""Exercise coach and a real AgentsView v0.53.0 process with synthetic inputs.

Set COACH_BIN and AGENTSVIEW_BIN to the two executables, then run with
Python 3.9+ on macOS or Linux. No packages or existing sessions are needed.
"""
import json
import http.client
import os
import signal
import socket
import sqlite3
import subprocess
import tempfile
import time
import uuid
from contextlib import contextmanager, closing
from datetime import datetime, timezone
from pathlib import Path

COACH = Path(os.environ["COACH_BIN"]).resolve(strict=True)
AGENTSVIEW = Path(os.environ["AGENTSVIEW_BIN"]).resolve(strict=True)
HISTORY = "SHOULD_NEVER_BE_INDEXED"


def line(**row):
    timestamp = datetime.now(timezone.utc).isoformat(timespec="milliseconds")
    return (json.dumps(dict(timestamp=timestamp, **row)) + "\n").encode()


def event(kind, **payload):
    return line(type=kind, payload=payload)


def message(text, role="user"):
    kind = "input_text" if role == "user" else "output_text"
    return event("response_item", type="message", role=role, content=[dict(type=kind, text=text)])


def codex_turn(sid):
    usage = dict(input_tokens=100, cached_input_tokens=40, output_tokens=12,
                 reasoning_output_tokens=5, total_tokens=112)
    # Lifetime counters include work from before the collector started.
    total = {k: 101 * v for k, v in usage.items()}
    record = event("token_usage_record", thread_id=sid, response_id="response_one",
                   usage=usage, thread_token_usage=total)
    return b"".join([
        event("turn_context", model="gpt-5.4", cwd="/synthetic/project"),
        message("Check a synthetic example"),
        event("response_item", type="custom_tool_call", name="exec",
              call_id="call_one", input="echo synthetic", status="completed"),
        event("response_item", type="custom_tool_call_output", call_id="call_one",
              output=[dict(type="input_text", text="Script completed\nOutput: ok")]),
        message("Complete.", "assistant"),
        record, record,
        event("event_msg", type="token_count",
              info=dict(last_token_usage=usage, total_token_usage=total)),
    ])


def claude_turn(sid):
    user_id = str(uuid.uuid4())
    usage = dict(input_tokens=13, cache_read_input_tokens=7,
                 cache_creation_input_tokens=3, output_tokens=9)
    return line(type="user", uuid=user_id, sessionId=sid, parentUuid=None,
                message=dict(role="user", content="Synthetic request")) + line(
        type="assistant", uuid=str(uuid.uuid4()), sessionId=sid, parentUuid=user_id,
        message=dict(id="msg_one", role="assistant", model="claude-sonnet-4-5",
                     content=[dict(type="text", text="Complete.")], usage=usage))


def wait_for(label, predicate):
    deadline = time.monotonic() + 15
    while time.monotonic() < deadline:
        if predicate():
            return
        time.sleep(0.08)
    raise TimeoutError(label)


@contextmanager
def run(root, demo=False):
    home = root / "home"
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        port = sock.getsockname()[1]
    command = [COACH, "-codex-dir", home / ".codex/sessions", "-claude-dir",
               home / ".claude/projects", "-state", root / "state",
               "-agentsview", AGENTSVIEW, "-port", str(port)]
    if demo:
        command.append("-demo-label")
    env = dict(HOME=str(home), PATH="/usr/bin:/bin", TMPDIR=str(root))
    log = root / "collector.log"
    before = set((root / "state").glob("run-*"))
    with log.open("w") as output:
        proc = subprocess.Popen(command, cwd=root, env=env, start_new_session=True,
                                stdout=output, stderr=subprocess.STDOUT)
        try:
            wait_for("coach startup", lambda: proc.poll() is not None or
                     "collector ready" in log.read_text())
            assert proc.poll() is None
            created = set((root / "state").glob("run-*")) - before
            assert len(created) == 1, created
            yield created.pop()
            assert proc.poll() is None
        except BaseException:
            print(log.read_text()[-1200:])
            raise
        finally:
            if proc.poll() is None:
                proc.send_signal(signal.SIGINT)
                try:
                    proc.wait(timeout=6)
                except subprocess.TimeoutExpired:
                    os.killpg(proc.pid, signal.SIGKILL)
                    proc.wait()
                    raise


def append(path, data):
    with path.open("ab", buffering=0) as f:
        written = f.write(data)
        assert written == len(data)


def new_rollout(folder):
    sid = str(uuid.uuid4())
    path = folder / f"rollout-{datetime.now():%Y-%m-%dT%H-%M-%S}-{sid}.jsonl"
    path.write_bytes(event("session_meta", id=sid, cwd="/synthetic/project"))
    return path


def live_tasks(root):
    line = next(row for row in (root / "collector.log").read_text().splitlines()
                if "coach url http://127.0.0.1:" in row)
    port = int(line.rsplit(":", 1)[1])
    with closing(http.client.HTTPConnection("127.0.0.1", port, timeout=3)) as client:
        client.request("GET", "/api/live")
        response = client.getresponse()
        assert response.status == 200
        raw = response.read()
        assert HISTORY.encode() not in raw and b"echo synthetic" not in raw
        return json.loads(raw)["tasks"]


def check(root):
    cx = root / "home/.codex/sessions" / datetime.now().strftime("%Y/%m/%d")
    cl = root / "home/.claude/projects/-synthetic-project"
    cx.mkdir(parents=True)
    cl.mkdir(parents=True)
    (root / "state").mkdir(mode=0o700)
    old = new_rollout(cx)
    sid = old.stem[-36:]
    tail = message(HISTORY)
    append(old, tail + tail[:20])
    claude_id = str(uuid.uuid4())
    other = cl / f"{claude_id}.jsonl"
    other.write_bytes(line(type="user", sessionId=claude_id, message=dict(content=HISTORY)))

    def forwarded():
        data = b"".join(f.read_bytes() for f in state.rglob("*.jsonl"))
        assert HISTORY.encode() not in data
        return data

    def indexed():
        db = state / ".agentsview/sessions.db"
        if not db.exists():
            return False
        with closing(sqlite3.connect(str(db))) as con:
            con.execute("PRAGMA query_only=ON")
            rows = con.execute("SELECT session_id,content,token_usage FROM messages").fetchall()
            tools = con.execute("SELECT tool_name,tool_use_id FROM tool_calls").fetchall()
        text = " ".join(row[1] for row in rows)
        assert HISTORY not in text
        if "resumed-line" not in text or not tools:
            return False
        assert text.count("resumed-line") == 1
        assert tools == [("exec", "call_one")], tools
        for key, counters in [(sid, (60, 40, 0, 12, 5)), (claude_id, (13, 7, 3, 9, 0))]:
            samples = [json.loads(u) for s, _, u in rows if s.endswith(key) and u and u != "{}"]
            if not samples:
                return False
            fields = ("input_tokens", "cache_read_input_tokens", "cache_creation_input_tokens",
                      "output_tokens", "reasoning_tokens")
            assert [tuple(u.get(k, 0) for k in fields) for u in samples] == [counters], samples
        return True

    with run(root) as state:
        assert not forwarded()
        append(old, tail[20:] + codex_turn(sid))
        append(other, claude_turn(claude_id))
        wait_for("live forwarding", lambda: b"call_one" in forwarded())
        fresh = new_rollout(cx)
        append(fresh, tail)
        half = message("resumed-line")
        append(fresh, half[:-3])
        time.sleep(1.2)
        assert b"resumed-line" not in forwarded()
        append(fresh, half[-3:])
        wait_for("AgentsView indexing", indexed)
        assert forwarded().count(b"resumed-line") == 1
        print("History isolation, split writes, custom tool and token counts verified")
        def live_counts():
            totals = sorted(t["tokens"] for t in live_tasks(root) if t["tokens"])
            return totals == [32, 112]
        wait_for("live token accounting", live_counts)
        append(fresh, message("只读排查，不要修改文件"))
        for i in range(3):
            key = f"retry_{i}"
            append(fresh, event("response_item", type="function_call", name="exec_command",
                                call_id=key, arguments=json.dumps({"cmd": "cat example.txt"})) +
                   event("response_item", type="function_call_output", call_id=key,
                         output="Process exited with code 1\nPermission denied"))
        wait_for("live retry alert", lambda: any(
            f["code"] == "retry_failure" for t in live_tasks(root) for f in t["findings"]))
        print("Live token accounting and repeated failure warning verified")
    append(old, message(HISTORY))
    with run(root) as state:
        assert not forwarded()
        append(old, message("after-restart"))
        wait_for("post-restart append", lambda: b"after-restart" in forwarded())
        assert forwarded().count(b"after-restart") == 1
        print("restart boundary verified")


if __name__ == "__main__":
    if not __debug__:
        raise RuntimeError("Run without -O so assertions are active")
    with tempfile.TemporaryDirectory(prefix="coach-integration-") as tmp:
        check(Path(tmp))
