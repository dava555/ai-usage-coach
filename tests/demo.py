"""Show synthetic cases in a temporary, isolated local dashboard."""
import json
from pathlib import Path
from tempfile import TemporaryDirectory
from time import sleep
from uuid import uuid4

from integration import append, claude_turn, event, message, new_rollout, run


def call(command, output):
    key = str(uuid4())
    return event("response_item", type="function_call", name="exec_command",
                 arguments=json.dumps({"cmd": command}), call_id=key) + event(
        "response_item", type="function_call_output", call_id=key, output=output)


def usage(tokens):
    return event("token_usage_record", response_id=str(uuid4()),
                 usage=dict(input_tokens=tokens, cached_input_tokens=40,
                            output_tokens=12, total_tokens=tokens + 12))


def examples(codex, claude):
    # One normal turn plus independent examples of the four feedback areas.
    sid = str(uuid4())
    append(claude / f"{sid}.jsonl", claude_turn(sid))
    append(new_rollout(codex), message("帮我优化一下这个项目"))
    append(new_rollout(codex), message("请修复问题并运行测试") +
           message("单元测试已通过。\n使用自评｜适合｜对齐｜有据｜精简｜待核", "assistant") + usage(100))
    output = "Synthetic build log line.\n" * 280
    append(new_rollout(codex), message("只读检查构建日志，预算 1000 tokens") +
           call("cat build.log", output) + call("cat build.log", output) +
           message("检查完成。重复拉取未变的日志浪费了上下文，下次只查新增行。\n"
                   "使用自评｜适合｜对齐｜待核｜冗余｜待核", "assistant") + usage(3200))
    path = new_rollout(codex)
    append(path, message("请在 1 秒内排查文件读取失败的原因"))
    for _ in range(3):
        sleep(0.8)
        append(path, call("cat sample.txt", "Process exited with code 1\nPermission denied"))
    append(path, message("缺少权限。三次读取没有进展，应先检查权限。\n"
                         "使用自评｜适合｜对齐｜有据｜待核｜空转", "assistant") + usage(160))


def demo(root):
    codex = root / "home/.codex/sessions"
    claude = root / "home/.claude/projects/-synthetic-project"
    for folder in (codex, claude, root / "state"):
        folder.mkdir(parents=True)
    old = new_rollout(codex)
    append(old, message("This historical row should be absent."))
    with run(root, demo=True):
        for row in (root / "collector.log").read_text().splitlines():
            if "coach url" in row:
                print("Open", row.split("coach url ")[1], "and use Ctrl+C to stop.", flush=True)
        examples(codex, claude)
        while True:
            sleep(1)


if __name__ == "__main__":
    with TemporaryDirectory(prefix="coach-demo-") as tmp:
        try:
            demo(Path(tmp))
        except KeyboardInterrupt:
            pass
