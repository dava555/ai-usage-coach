package coach

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

func check(t *testing.T, item task, want ...string) {
	t.Helper()
	var got []string
	for _, f := range item.Findings {
		got = append(got, f.Code)
		if f.Evidence == "" || f.Advice == "" {
			t.Fatal("finding missing explanation")
		}
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestScopeAndClaims(t *testing.T) {
	edit := tool{Name: "Edit", Input: "x", Result: "ok"}
	run := tool{Name: "exec", Category: "Bash", Commands: []string{"go test ./..."}, Result: "ok\tservice\n? utils [no test files]"}
	echo := tool{Name: "exec", Category: "Bash", Input: "echo 'go test ./...'", Result: "go test"}
	for _, c := range []struct {
		prompt string
		calls  []tool
		reply  string
		want   []string
	}{
		{"请只读检查，不要修改文件", []tool{edit}, "", []string{"scope"}},
		{"实现一个只读接口", []tool{edit}, "", nil},
		{"请运行测试", []tool{echo}, "单元测试已通过", []string{"verification"}},
		{"请运行测试", []tool{run}, "单元测试通过", nil},
		{"改代码并运行测试", []tool{run, edit}, "单测已通过", []string{"verification"}},
		{"请运行测试", nil, "未运行测试", nil},
		{"帮我修复这个问题", nil, "", []string{"prompt"}},
	} {
		t.Run(c.prompt, func(t *testing.T) {
			rows := []message{{Role: "user", Content: c.prompt}, {Role: "assistant", Tools: c.calls}, {Role: "assistant", Content: c.reply}}
			check(t, assess(session{}, 1, rows), c.want...)
		})
	}
}

func TestBudgetsAndTime(t *testing.T) {
	start := time.Now()
	rows := []message{
		{Role: "user", Content: "请在 1 秒内完成，预算 1k tokens", Time: start},
		{Role: "assistant", Time: start.Add(1500 * time.Millisecond), Usage: usage{Input: 100, Read: 800, Write: 20, Output: 82}},
	}
	item := assess(session{}, 1, rows)
	check(t, item, "time_budget", "token_budget")
	if item.Tokens != 1002 || item.Cached != 800 || item.Output != 82 {
		t.Fatal(item)
	}
	rows[0].Content = "查询最近5分钟内的日志"
	rows[1].Time = start.Add(time.Hour)
	check(t, assess(session{}, 1, rows))
}

func TestRetryEvidence(t *testing.T) {
	start := time.Now()
	failed := tool{Name: "exec_command", Category: "Bash", Input: "cat private-file", Result: "Permission denied"}
	rows := []message{{Role: "user", Content: "只读查询", Time: start}}
	for i := range 3 {
		rows = append(rows, message{Ordinal: i + 1, Time: start.Add(time.Duration(45*i) * time.Second), Tools: []tool{failed}})
	}
	item := assess(session{}, 1, rows)
	check(t, item, "retry_failure", "retry_time")
	data, _ := json.Marshal(item)
	if strings.Contains(string(data), "private-file") || strings.Contains(string(data), "Permission denied") {
		t.Fatal("tool contents exposed")
	}
	rows[2].Compact = true
	check(t, assess(session{}, 1, rows))
	rows[2] = message{Role: "user", Content: "继续"}
	for _, r := range evaluate(session{}, rows) {
		check(t, r)
	}
}

func TestOutputDigest(t *testing.T) {
	var index ReadIndex
	calls := []tool{}
	for _, id := range []string{"a", "b"} {
		index.ObserveClaude([]byte(`{"sessionId":"abc","message":{"content":[{"type":"tool_result","tool_use_id":"` + id + `","content":"` + strings.Repeat("x", 5000) + `"}]}}`))
		calls = append(calls, tool{Name: "Read", ID: id, Input: "same"})
	}
	rows := []message{{Role: "user", Content: "查日志"}, {Role: "assistant", Tools: calls}}
	index.annotate("other", rows)
	check(t, assess(session{}, 1, rows))
	index.annotate("abc", rows)
	check(t, assess(session{}, 1, rows), "duplicate_output")
	rows[1].Tools = append([]tool{calls[0], {Name: "Edit"}}, calls[1])
	check(t, assess(session{}, 1, rows))
}

func TestLongTurnAndTransientError(t *testing.T) {
	bad := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/sessions" {
			rev := "1"
			if bad {
				rev = "2"
			}
			json.NewEncoder(w).Encode(map[string]any{"sessions": []session{{ID: "sample", Agent: "codex", Revision: rev, Turns: 1}}})
			return
		}
		if bad {
			http.Error(w, "failure", 503)
			return
		}
		var rows []message
		if r.URL.Query().Get("from") == "0" {
			rows = []message{{Ordinal: 0, Role: "user", Content: "帮我优化一下这个项目"}}
		} else {
			for i := 200; i > 0; i-- {
				rows = append(rows, message{Ordinal: i, Role: "assistant", Usage: usage{Input: 1}})
			}
		}
		json.NewEncoder(w).Encode(map[string]any{"transcript_revision": "1", "messages": rows})
	}))
	defer srv.Close()
	ctx := context.Background()
	cache, items, err := refresh(ctx, srv.URL, nil, nil)
	if err != nil || len(items) != 1 || items[0].Tokens != 200 {
		t.Fatalf("lost long turn %v %v", items, err)
	}
	bad = true
	_, items, err = refresh(ctx, srv.URL, cache, nil)
	if err == nil || len(items) != 1 || items[0].Tokens != 200 {
		t.Fatal("missing stale data warning")
	}
}
