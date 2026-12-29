package capture

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestIncrementalCapture(t *testing.T) {
	for _, codex := range []bool{true, false} {
		t.Run(fmt.Sprintf("codex=%t", codex), func(t *testing.T) {
			in, out := t.TempDir(), t.TempDir()
			name := "rollout-synthetic.jsonl"
			path := filepath.Join(in, name)
			start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
			record := func(text string) string {
				kind := "user"
				if codex {
					kind = "response_item"
				}
				return fmt.Sprintf("{\"type\":%q,\"timestamp\":\"2026-01-02T00:00:00Z\",\"text\":%q}\n", kind, text)
			}
			// A future timestamp alone must not bypass the original EOF.
			if err := os.WriteFile(path, []byte(record("before")), 0600); err != nil {
				t.Fatal(err)
			}
			s, err := Open(in, out, codex)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			ctx := context.Background()
			if err := s.Baseline(ctx); err != nil {
				t.Fatal(err)
			}
			appendData := func(data string) {
				t.Helper()
				f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := f.WriteString(data); err != nil {
					t.Fatal(err)
				}
				if err := f.Close(); err != nil {
					t.Fatal(err)
				}
				if err := s.Poll(ctx, start); err != nil {
					t.Fatal(err)
				}
			}
			old := strings.Replace(record("old"), "2026", "2025", 1)
			appendData(old + "not valid\n" + `{"type":"compacted","timestamp":"2026-01-02T00:00:00Z","payload":{"replacement_history":["before"],"message":"summary"}}` + "\n" +
				`{"type":"user","timestamp":"2026-01-02T00:00:00Z","isCompactSummary":true,"message":"summary"}` + "\n")
			big := record(strings.Repeat("b", 100000))
			appendData(big[:73000])
			appendData(big[73000 : len(big)-1])
			if b, _ := os.ReadFile(filepath.Join(out, name)); bytes.Contains(b, []byte("bbbb")) {
				t.Fatal("unterminated row emitted")
			}
			appendData("\n" + record("after"))
			if err := s.Poll(ctx, start); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(filepath.Join(out, name))
			if err != nil {
				t.Fatal(err)
			}
			want := big + record("after")
			if codex {
				want = "{\"timestamp\":\"2026-01-02T00:00:00Z\",\"type\":\"compacted\",\"payload\":{}}\n" + want
			}
			if string(data) != want {
				t.Fatalf("unexpected transcript, got %d bytes, want %d", len(data), len(want))
			}
		})
	}
}
