package coach

import "strings"

type semantic struct {
	State      string `json:"state"`
	Native     bool   `json:"native,omitempty"`
	Delegation string `json:"delegation,omitempty"`
	Alignment  string `json:"alignment,omitempty"`
	Delivery   string `json:"delivery,omitempty"`
	Context    string `json:"context,omitempty"`
	Elapsed    string `json:"elapsed,omitempty"`
	Ordinals   []int  `json:"ordinals,omitempty"`
}

var dimensions = []map[string]string{
	{"适合": "suitable", "可简化": "shortcut"},
	{"对齐": "on_track", "越界": "scope_creep", "过度设计": "overengineered"},
	{"有据": "supported", "缺项": "missing", "矛盾": "contradicted"},
	{"精简": "efficient", "冗余": "redundant"},
	{"合理": "reasonable", "空转": "stalled"},
}

// A native assessment is an untrusted self-report. Keep only known labels,
// bind it to this turn, and never let it clear an independent rule finding.
func selfReview(agent string, first, last message) semantic {
	if agent != "codex" || first.Subtype == "harness_message" || last.Role != "assistant" || last.Thinking || last.System || last.Compact || len(last.Tools) > 0 {
		return semantic{State: "off"}
	}
	text := strings.TrimSpace(last.Content)
	line := text[strings.LastIndexByte(text, '\n')+1:]
	if !strings.HasPrefix(line, "使用自评｜") {
		return semantic{State: "off"}
	}
	parts := strings.SplitN(line, "｜", len(dimensions)+2)[1:]
	invalid := semantic{State: "invalid", Native: true}
	if len(parts) != len(dimensions) {
		return invalid
	}
	for i, p := range parts {
		if p == "待核" {
			parts[i] = "unknown"
			continue
		}
		parts[i] = dimensions[i][p]
		if parts[i] == "" {
			return invalid
		}
	}
	return semantic{
		State: "ready", Native: true, Delegation: parts[0], Alignment: parts[1],
		Delivery: parts[2], Context: parts[3], Elapsed: parts[4],
		Ordinals: []int{first.Ordinal, last.Ordinal},
	}
}

var suggestions = map[string]finding{
	"shortcut":       {Area: "使用方式", Title: "可以减少一次委托", Advice: "检查能否用已有命令或固定模板直接完成。"},
	"scope_creep":    {Area: "产出", Title: "可能超出任务范围", Advice: "对照授权范围检查额外动作，暂停未确认的修改。"},
	"overengineered": {Area: "使用方式", Title: "方案可能过于复杂", Advice: "先满足明确的验收条件，列出可以去掉的步骤。"},
	"missing":        {Area: "产出", Title: "交付可能缺项", Advice: "逐项对照用户要求，补齐缺失的结果。"},
	"contradicted":   {Area: "产出", Title: "结论可能与证据冲突", Advice: "回到原始结果核对结论，纠正不一致的陈述。"},
	"redundant":      {Area: "Token", Title: "上下文可能重复", Advice: "复用未变化的结果，只读需要核对的片段。"},
	"stalled":        {Area: "耗时", Title: "可能存在无效等待", Advice: "确认阻塞条件和下次检查时间，停止原样重试。"},
}

func (t *task) addSuggestions() {
	s := t.Semantic
	if s.State != "ready" {
		return
	}
	for _, label := range []string{s.Delegation, s.Alignment, s.Delivery, s.Context, s.Elapsed} {
		if f, ok := suggestions[label]; ok {
			f.Code = "semantic_" + label
			f.Source = "semantic"
			f.Level = "tip"
			f.Evidence = "模型根据本轮请求和答复推断，需结合原始记录核对。"
			f.Ordinal = s.Ordinals[len(s.Ordinals)-1]
			t.add(f)
		}
	}
}
