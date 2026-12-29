# AI Usage Coach

A live, local companion for Codex and Claude Code. New events are filtered before [AgentsView](https://github.com/kenn-io/agentsview) indexes them. A separate Chinese-language dashboard shows evidence and practical suggestions for each user turn. It uses local rules, requires no model calls and never blocks the agent.

## Try it with synthetic data

Use Go 1.25+, Python 3.9+ and the [AgentsView v0.53.0 CLI](https://github.com/kenn-io/agentsview/releases/tag/v0.53.0). Put the CLI on PATH or set AGENTSVIEW_BIN to its absolute path. No API key is required.

```sh
go build -o coach .
export COACH_BIN="$PWD/coach"
export AGENTSVIEW_BIN="$(command -v agentsview)"
python3 -B tests/demo.py
```

Open the printed URL. The demo writes five synthetic tasks after startup. Select a category or a task, then open its source session to compare the signal with the original evidence. Stop with Ctrl+C.

## What the coach checks

- **使用方式 · Working with the agent.** Suggest a more specific objective for an ambiguous opening request. Flag three consecutive failures with matching tool names and arguments. Successful polls and empty search results alone do not qualify.
- **产出 · Delivery evidence.** Flag apparent edits under explicit read-only instructions or a claim of passing tests without corresponding execution evidence in the turn. External CI may hold additional evidence.
- **Token · Context use.** Show metered tokens including cache reads and writes. Reasoning output is already part of output. Flag an explicit budget overrun or another identical read of at least 4,096 characters with the same arguments. An edit or compaction breaks the comparison. Repeated characters are not a savings estimate.
- **耗时 · Elapsed time.** Compare the observed event span with a stated time limit, or flag a repeated failure sequence spanning at least 90 seconds. Waiting can be necessary. No event is invented when a task is silent.

Rules recognize selected Chinese and English expressions. For example, try `请在 2 分钟内完成，只读检查，预算 5000 tokens`. A task is a visible user turn. Follow-ups may still belong to the same larger goal. Suggestions are not proof that time was wasted or that a deliverable is correct.

## Monitor selected directories

Only opt in to directories whose new content you are comfortable storing locally. Either flag can be used alone. Wait for **collector ready** before starting the work you want to observe.

```sh
./coach -agentsview "$AGENTSVIEW_BIN" -coach-port 18632 \
  -codex-dir "${CODEX_HOME:-$HOME/.codex}/sessions" \
  -claude-dir "$HOME/.claude/projects"
```

Open [live coaching](http://127.0.0.1:18632) or [AgentsView](http://127.0.0.1:18630). The coach selects an available port if `-coach-port` is omitted. Change the AgentsView port with `-port`. The source files are opened read-only. The dashboard listens on loopback. Other processes on the machine may be able to access it.

### Scope and privacy

- The coach checks the local AgentsView API approximately once a second. Browsers refresh every two seconds. It caches derived results by transcript revision for up to 50 sessions. The latest 200 messages are evaluated per session, paging back up to 1,000 messages if the latest turn starts earlier. Long sessions may therefore show only recent turns. Unavailable or oversized responses can leave stale results with a warning.
- The coach endpoint exposes session IDs, turn numbers, activity metrics, message ordinals and rule findings. It does not return raw prompts, command arguments or tool output. The separate AgentsView dashboard can show the original messages. The collector keeps up to 4,096 large Claude result fingerprints in memory so AgentsView can keep omitting Read result bodies from its own database.

- At startup the collector records file identities and sizes. It polls every 500 ms, skips old bytes, waits for complete JSONL lines and rejects events timestamped before readiness. It can pick up a new turn in an existing file without importing its earlier turns.
- Each launch creates a new isolated HOME, source mirror and database. Default temporary data is removed on normal exit. An abrupt termination can leave files behind. To keep a run, pass an existing private directory outside both inputs with `-state`. Previous runs are never reopened by the collector.
- New prompts and tool results can contain private material, including quotations from earlier conversations. Known compaction summaries and replacement histories are filtered while retaining boundary metadata. This is an event-time boundary, not content redaction. Avoid exporting sensitive data or enabling other sources in the dashboard.
- The child runs with a minimal environment, telemetry and update checks off, and HTTP(S) proxies set to a closed loopback endpoint to prevent automatic pricing downloads. This is not an OS network sandbox. Built-in price estimates can be outdated.
- Input roots must exist. Nested symlinks, malformed or missing timestamps and records over 64 MiB are skipped. Observed replacements and truncations reset to EOF, so the first batch in a rewritten file may be lost. Unobserved rewrites and clock skew can also affect counts. Starting mid-turn may leave incomplete context.

## Verify

```sh
go test -race ./...
go vet ./...
COACH_BIN="$PWD/coach" AGENTSVIEW_BIN="$AGENTSVIEW_BIN" python3 -B tests/integration.py
```

The integration test launches a real, isolated AgentsView process and checks SQLite for history isolation, split writes, custom tool calls, duplicate and mirrored usage reports, cache accounting and restart behavior. The synthetic tests do not establish compatibility with every client version.

## Reuse

The failure heuristics in [agentsview_failure.go](internal/coach/agentsview_failure.go) are adapted from [AgentsView tool health](https://github.com/kenn-io/agentsview/blob/v0.53.0/internal/signals/toolhealth.go). [Prompt Sensei](https://github.com/chengzhongwei/Prompt-sensei/blob/ea1e3810c26ff3bb115be8019739439f6ae8f41c/scripts/lib/coaching.ts) supplied the task-specific coaching priorities, localized and narrowed to standalone prompts ([Apache-2.0](third_party/Prompt-sensei.LICENSE)). The repeated-output logic ports [agent-cost](https://github.com/yingxiangge/agent-cost/blob/248895f5698d4863db91d56c3a29ff6657ea7882/src/agent_cost/analyze.py) to Go with additional safeguards for changed inputs and edits ([MIT](third_party/agent-cost.LICENSE)).

The bounded reader in [internal/capture/linereader.go](internal/capture/linereader.go) is adapted from [AgentsView v0.53.0](https://github.com/kenn-io/agentsview/blob/v0.53.0/internal/parser/linereader.go) under its [MIT license](third_party/agentsview/LICENSE). The original CLI runs separately and provides provider-specific parsing, deduplication, storage, analytics and the web UI. No upstream binaries or user sessions are distributed here.
