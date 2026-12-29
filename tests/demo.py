"""Show two synthetic sessions in a temporary local AgentsView dashboard."""
from pathlib import Path
from tempfile import TemporaryDirectory
from time import sleep
from uuid import uuid4

from integration import append, claude_turn, codex_turn, message, new_rollout, run


def demo(root):
    codex = root / "home/.codex/sessions"
    claude = root / "home/.claude/projects/-synthetic-project"
    for folder in (codex, claude, root / "state"):
        folder.mkdir(parents=True)
    old = new_rollout(codex)
    append(old, message("This historical row should be absent."))
    with run(root):
        log = (root / "collector.log").read_text()
        url = next(row.split("dashboard ")[1] for row in log.splitlines()
                   if "collector ready" in row)
        append(old, codex_turn(old.stem[-36:]))
        sid = str(uuid4())
        append(claude / f"{sid}.jsonl", claude_turn(sid))
        print(f"Open {url} for synthetic Codex and Claude sessions. Ctrl+C to stop.", flush=True)
        while True:
            sleep(1)


if __name__ == "__main__":
    with TemporaryDirectory(prefix="coach-demo-") as tmp:
        try:
            demo(Path(tmp))
        except KeyboardInterrupt:
            pass
