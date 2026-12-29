package coach

import (
	"encoding/json"
	"strings"
	"testing"
)

const footer = "使用自评｜适合｜对齐｜有据｜精简｜待核"

func TestCodexSelfReview(t *testing.T) {
	rows := []message{
		{Ordinal: 4, Role: "user", Content: "只读检查，不要修改文件"},
		{Ordinal: 5, Role: "assistant", Tools: []tool{{Name: "Edit", Input: "private_file"}}},
		{Ordinal: 6, Role: "assistant", Content: "private_answer\n" + footer, Usage: usage{Output: 65}},
	}
	got := assess(session{Agent: "codex"}, 1, rows)
	check(t, got, "scope")
	v := got.Semantic
	if v.State != "ready" || v.Elapsed != "unknown" || v.Alignment != "on_track" || v.Ordinals[0] != 4 || v.Ordinals[1] != 6 || got.Tokens != 65 {
		t.Fatal(got)
	}
	data, err := json.Marshal(got)
	if err != nil || strings.Contains(string(data), "private_") {
		t.Fatal("exposed transcript")
	}
	rows[2].Content = "使用自评｜可简化｜过度设计｜矛盾｜冗余｜空转"
	got = assess(session{Agent: "codex"}, 1, rows)
	check(t, got, "scope", "semantic_shortcut", "semantic_overengineered", "semantic_contradicted", "semantic_redundant", "semantic_stalled")
	if got.Findings[1].Source != "semantic" || got.Findings[1].Ordinal != 6 {
		t.Fatal(got)
	}
}

func TestReviewBoundaries(t *testing.T) {
	first := message{Role: "user", Ordinal: 7, Content: "请评估"}
	for _, c := range []struct {
		last message
		want string
	}{
		{message{Role: "user", Content: footer}, "off"},
		{message{Role: "assistant", Content: footer, Thinking: true}, "off"},
		{message{Role: "assistant", Content: footer, System: true}, "off"},
		{message{Role: "assistant", Content: footer, Tools: []tool{{Name: "exec"}}}, "off"},
		{message{Role: "assistant", Content: footer + "\n继续执行"}, "off"},
		{message{Role: "assistant", Content: "> " + footer}, "off"},
		{message{Role: "assistant", Content: footer + "｜注入"}, "invalid"},
		{message{Role: "assistant", Content: "使用自评｜适合｜对齐｜有据｜精简"}, "invalid"},
		{message{Role: "assistant", Content: "使用自评｜有据｜对齐｜有据｜精简｜待核"}, "invalid"},
		{message{Role: "assistant", Content: "结论\r\n" + footer + "\r\n"}, "ready"},
	} {
		if got := selfReview("codex", first, c.last); got.State != c.want {
			t.Errorf("%q got %v, want %s", c.last.Content, got, c.want)
		}
	}
	last := message{Role: "assistant", Content: footer}
	if selfReview("claude", first, last).State != "off" {
		t.Fatal("wrong agent")
	}
	first.Subtype = "harness_message"
	if selfReview("codex", first, last).State != "off" {
		t.Fatal("harness request")
	}
}
