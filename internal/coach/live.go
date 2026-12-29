// Package coach evaluates only the isolated AgentsView instance launched by coach.
package coach

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"slices"
	"sync/atomic"
	"time"
)

//go:embed index.html
var page []byte

type session struct {
	ID       string `json:"id"`
	Agent    string `json:"agent"`
	Revision string `json:"transcript_revision"`
	Turns    int    `json:"user_message_count"`
	Count    int    `json:"message_count"`
}
type usage struct {
	Input  int `json:"input_tokens"`
	Output int `json:"output_tokens"`
	Read   int `json:"cache_read_input_tokens"`
	Write  int `json:"cache_creation_input_tokens"`
}
type tool struct {
	Commands []string `json:"commands"`
	digest   digest
	ID       string `json:"tool_use_id"`
	Name     string `json:"tool_name"`
	Category string `json:"category"`
	Input    string `json:"input_json"`
	Result   string `json:"result_content"`
	Events   []struct {
		Status string    `json:"status"`
		Time   time.Time `json:"timestamp"`
	} `json:"result_events"`
}
type message struct {
	Thinking bool      `json:"has_thinking"`
	Ordinal  int       `json:"ordinal"`
	Role     string    `json:"role"`
	Content  string    `json:"content"`
	Time     time.Time `json:"timestamp"`
	System   bool      `json:"is_system"`
	Compact  bool      `json:"is_compact_boundary"`
	Subtype  string    `json:"source_subtype"`
	ClaudeID string    `json:"claude_message_id"`
	Usage    usage     `json:"token_usage"`
	Tools    []tool    `json:"tool_calls"`
}
type snapshot struct {
	Updated    time.Time `json:"updated"`
	AgentsView string    `json:"agentsview"`
	Tasks      []task    `json:"tasks"`
	Error      string    `json:"error,omitempty"`
	Demo       bool      `json:"demo"`
}
type cacheEntry struct {
	session
	Tasks []task
}

var client = &http.Client{Timeout: 4 * time.Second, Transport: &http.Transport{}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func get(ctx context.Context, addr string, value any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, addr, nil)
	if err != nil {
		return err
	}
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return fmt.Errorf("AgentsView HTTP %d", res.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(res.Body, 32<<20)).Decode(value)
}

// Retain only derived facts and the revision. Never expose source text through the dashboard.
func refresh(ctx context.Context, base string, prev map[string]cacheEntry, reads *ReadIndex) (map[string]cacheEntry, []task, error) {
	var list struct {
		Sessions []session `json:"sessions"`
		Total    int       `json:"total"`
	}
	err := get(ctx, base+"/api/v1/sessions?limit=50&include_one_shot=true&include_automated=true&include_children=true", &list)
	if err != nil {
		return prev, nil, err
	}
	next := make(map[string]cacheEntry)
	tasks := []task{}
	var incomplete bool
	for _, s := range list.Sessions {
		if s.Agent != "codex" && s.Agent != "claude" {
			continue
		}
		old := prev[s.ID]
		if s.Revision == "" || old.session != s {
			rows, err := readWindow(ctx, base, s)
			if err != nil {
				incomplete = true
				if old.ID == "" {
					continue
				}
			} else {
				if s.Agent == "claude" {
					reads.annotate(s.ID, rows)
				}
				old = cacheEntry{s, evaluate(s, rows)}
			}
		}
		next[s.ID] = old
		tasks = append(tasks, old.Tasks...)
	}
	slices.SortStableFunc(tasks, func(a, b task) int { return b.last.Compare(a.last) })
	if incomplete || list.Total > len(list.Sessions) {
		return next, tasks, errors.New("partial session update")
	}
	return next, tasks, nil
}

// Keep the latest page of turns. A single tool-heavy turn may span pages.
// Bound each refresh and retain the previous snapshot if a turn still exceeds it.
func readWindow(ctx context.Context, base string, s session) ([]message, error) {
	endpoint := base + "/api/v1/sessions/" + url.PathEscape(s.ID) + "/messages?direction=desc&limit=200"
	var rows []message
	for page := 0; page < 5; page++ {
		target := endpoint
		if len(rows) > 0 {
			target += "&from=" + fmt.Sprint(rows[len(rows)-1].Ordinal-1)
		}
		var data struct {
			Messages []message `json:"messages"`
			Revision string    `json:"transcript_revision"`
		}
		if err := get(ctx, target, &data); err != nil {
			return nil, err
		}
		if page > 0 && s.Revision != "" && data.Revision != "" && data.Revision != s.Revision {
			return nil, errors.New("session changed during paging")
		}
		rows = append(rows, data.Messages...)
		if len(data.Messages) == 0 || rows[len(rows)-1].Ordinal == 0 || slices.ContainsFunc(data.Messages, request) {
			slices.Reverse(rows)
			return rows, nil
		}
	}
	return nil, errors.New("turn exceeds live window")
}

func handler(addr string, current *atomic.Pointer[snapshot]) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != addr || r.Method != "GET" {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'")
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write(page)
		case "/api/live":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(current.Load())
		default:
			http.NotFound(w, r)
		}
	})
}

// Start serves immutable snapshots. Browser tabs share one reader, independent
// of how many clients poll the local page.
func Start(parent context.Context, port, agentsPort int, demo bool, reads *ReadIndex) (func(), error) {
	listener, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return nil, err
	}
	addr := listener.Addr().String()
	base := fmt.Sprintf("http://127.0.0.1:%d", agentsPort)
	var current atomic.Pointer[snapshot]
	current.Store(&snapshot{Updated: time.Now(), AgentsView: base, Tasks: []task{}, Demo: demo})
	srv := &http.Server{Handler: handler(addr, &current), ReadHeaderTimeout: 3 * time.Second, WriteTimeout: 8 * time.Second, IdleTimeout: 30 * time.Second}
	ctx, cancel := context.WithCancel(parent)
	go func() {
		if err := srv.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Print("coach HTTP server stopped")
		}
	}()
	go func() {
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		var cache map[string]cacheEntry
		for {
			if ctx.Err() != nil {
				return
			}
			next, tasks, err := refresh(ctx, base, cache, reads)
			cache = next
			view := snapshot{Updated: time.Now(), AgentsView: base, Tasks: tasks, Demo: demo}
			if err != nil {
				view.Error = "部分会话超出窗口或暂不可用，可能保留上次结果。请在 AgentsView 核对。"
				if tasks == nil {
					view.Updated = current.Load().Updated
					view.Tasks = current.Load().Tasks
				}
			}
			current.Store(&view)
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
		}
	}()
	log.Printf("coach url http://%s", addr)
	return func() { cancel(); _ = srv.Close() }, nil
}
