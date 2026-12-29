# AI Usage Coach

A local dashboard for tracking **new** Codex and Claude Code activity. Phase 1 filters session events before [AgentsView](https://github.com/kenn-io/agentsview) indexes them. It shows tool calls, session activity and token usage. Judging whether a task was worthwhile or took too long is future work.

## Try it with synthetic data

Use Go 1.25+, Python 3.9+ and the [AgentsView v0.53.0 CLI](https://github.com/kenn-io/agentsview/releases/tag/v0.53.0). Put the CLI on PATH or set AGENTSVIEW_BIN to its absolute path. No API key is required.

```sh
go build -o coach .
export COACH_BIN="$PWD/coach"
export AGENTSVIEW_BIN="$(command -v agentsview)"
python3 -B tests/demo.py
```

Open the printed local URL and select **Usage**. The two synthetic sessions account for 112 Codex tokens and 32 Claude tokens. If a session is hidden, include single-turn sessions in the filters. Stop with Ctrl+C.

## Monitor selected directories

Only opt in to directories whose new content you are comfortable storing locally. Either flag can be used alone. Wait for **collector ready** before starting the work you want to observe.

```sh
./coach -agentsview "$AGENTSVIEW_BIN" \
  -codex-dir "${CODEX_HOME:-$HOME/.codex}/sessions" \
  -claude-dir "$HOME/.claude/projects"
```

Open [the local dashboard](http://127.0.0.1:18630). Change the port with `-port`. The source files are opened read-only. The dashboard listens on loopback. Other processes on the machine may be able to access it.

### Scope and privacy

- At startup the collector records file identities and sizes. It polls every 500 ms, skips old bytes, waits for complete JSONL lines and rejects events timestamped before readiness. It can pick up a new turn in an existing file without importing its earlier turns.
- Each launch creates a new isolated HOME, source mirror and database. Default temporary data is removed on normal exit. An abrupt termination can leave files behind. To keep a run, pass an existing private directory outside both inputs with `-state`. Previous runs are never reopened by the collector.
- New prompts and tool results can contain private material, including quotations from earlier conversations. Known compaction summaries and replacement histories are filtered. This is an event-time boundary, not content redaction. Avoid exporting sensitive data or enabling other sources in the dashboard.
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

The bounded reader in [internal/capture/linereader.go](internal/capture/linereader.go) is adapted from [AgentsView v0.53.0](https://github.com/kenn-io/agentsview/blob/v0.53.0/internal/parser/linereader.go) under its [MIT license](third_party/agentsview/LICENSE). The original CLI runs separately and provides provider-specific parsing, deduplication, storage, analytics and the web UI. No upstream binaries or user sessions are distributed here.
