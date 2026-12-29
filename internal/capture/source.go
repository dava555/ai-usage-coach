// Package capture feeds AgentsView a separate, append-only view of live events.
package capture

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

type cursor struct {
	file   fs.FileInfo
	offset int64
}

type Source struct {
	// OnRecord consumes a borrowed, filtered row synchronously before indexing.
	OnRecord func([]byte)
	root     *os.Root
	dest     *os.Root
	codex    bool
	start    time.Time
	files    map[string]cursor
}

func Open(dir, output string, codex bool) (*Source, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	dest, err := os.OpenRoot(output)
	if err != nil {
		root.Close()
		return nil, err
	}
	return &Source{root: root, dest: dest, codex: codex, files: make(map[string]cursor)}, nil
}

func (s *Source) Close() { s.root.Close(); s.dest.Close() }

// Baseline only file identities and lengths. Do not parse or copy old bytes.
func (s *Source) Baseline(ctx context.Context) error {
	return s.scan(ctx, true)
}

func (s *Source) Poll(ctx context.Context, start time.Time) error {
	s.start = start
	return s.scan(ctx, false)
}

func (s *Source) scan(ctx context.Context, baseline bool) error {
	return fs.WalkDir(s.root.FS(), ".", func(name string, d fs.DirEntry, err error) error {
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !d.Type().IsRegular() || !strings.HasSuffix(name, ".jsonl") {
			return nil
		}
		if s.codex && !strings.HasPrefix(d.Name(), "rollout-") {
			return nil
		}
		info, err := d.Info()
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		prev, known := s.files[name]
		if baseline {
			s.files[name] = cursor{info, info.Size()}
			return nil
		}
		if known && (!os.SameFile(prev.file, info) || info.Size() < prev.file.Size()) {
			// A replacement may be a replay. Never backfill it.
			s.files[name] = cursor{info, info.Size()}
			log.Printf("source replaced or truncated, resuming at EOF")
			return nil
		}
		if known && prev.file.Size() == info.Size() {
			return nil
		}
		if info.Size() == 0 {
			s.files[name] = cursor{info, 0}
			return nil
		}
		return s.forward(ctx, name, info, prev.offset)
	})
}

var suffix = regexp.MustCompile(`(?i)([a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12})\.jsonl$`)

func (s *Source) forward(ctx context.Context, name string, info fs.FileInfo, offset int64) error {
	f, err := s.root.Open(name)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	current, err := f.Stat()
	if err != nil {
		return err
	}
	if !current.Mode().IsRegular() || !os.SameFile(info, current) {
		return nil
	}

	lr := newLineReaderContext(ctx, io.NewSectionReader(f, offset, info.Size()-offset), 64<<20)
	defer releaseLineReader(lr)
	var out *os.File
	defer func() {
		if out != nil {
			out.Close()
		}
	}()
	consumed := int64(0)
	for {
		row, ok := lr.nextBytes()
		if !ok || !lr.terminated {
			break
		}
		consumed = lr.bytesRead
		row, event := s.filter(row)
		if row == nil {
			continue
		}
		if out == nil {
			if err := s.dest.MkdirAll(filepath.Dir(name), 0700); err != nil {
				return err
			}
			out, err = s.dest.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0600)
			if err != nil {
				return err
			}
			if s.codex && event.Type != "session_meta" {
				stat, err := out.Stat()
				if err != nil {
					return err
				}
				if m := suffix.FindStringSubmatch(name); stat.Size() == 0 && m != nil {
					// Recover the session ID from the file name, never its old metadata.
					if _, err = fmt.Fprintf(out, "{\"timestamp\":%q,\"type\":\"session_meta\",\"payload\":{\"id\":%q}}\n", event.Timestamp.Format(time.RFC3339Nano), m[1]); err != nil {
						return err
					}
				}
			}
		}
		if s.OnRecord != nil {
			s.OnRecord(row)
		}
		// The borrowed read buffer must not be extended in place.
		if _, err := out.Write(append(row[:len(row):len(row)], '\n')); err != nil {
			return err
		}
	}
	if err := lr.Err(); err != nil {
		return err
	}
	if lr.SkippedLines() > 0 {
		log.Printf("skipped %d oversized record(s)", lr.SkippedLines())
	}
	s.files[name] = cursor{info, offset + consumed}
	return nil
}

type envelope struct {
	Timestamp time.Time `json:"timestamp"`
	Type      string    `json:"type"`
	Summary   bool      `json:"isCompactSummary"`
}

// A newly written fork can include earlier events; compaction can also wrap
// an old conversation inside a new record. Keep the boundary without its text.
func (s *Source) filter(row []byte) ([]byte, envelope) {
	var event envelope
	if json.Unmarshal(row, &event) != nil || event.Timestamp.Before(s.start) || (s.codex && event.Summary) {
		return nil, event
	}
	if s.codex {
		switch event.Type {
		case "compacted":
			row = []byte(fmt.Sprintf(`{"timestamp":%q,"type":"compacted","payload":{}}`, event.Timestamp.Format(time.RFC3339Nano)))
		case "session_meta", "turn_context", "response_item", "event_msg", "token_usage_record":
		default:
			return nil, event
		}
	} else if event.Summary {
		// Keep only the Claude DAG links so retries do not span compaction.
		var boundary struct {
			envelope
			UUID    string `json:"uuid"`
			Parent  string `json:"parentUuid"`
			Session string `json:"sessionId"`
		}
		if json.Unmarshal(row, &boundary) != nil || boundary.UUID == "" || boundary.Session == "" {
			return nil, event
		}
		boundary.Type = "user"
		row, _ = json.Marshal(boundary)
	} else {
		switch event.Type {
		case "user", "assistant", "system", "progress":
		default:
			return nil, event
		}
	}
	return row, event
}
