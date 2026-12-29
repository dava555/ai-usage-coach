package coach

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

type finding struct {
	Code     string `json:"code"`
	Area     string `json:"area"`
	Level    string `json:"level"`
	Title    string `json:"title"`
	Evidence string `json:"evidence"`
	Advice   string `json:"advice"`
	Ordinal  int    `json:"ordinal"`
	Source   string `json:"source,omitempty"`
}
type task struct {
	ID       string    `json:"id"`
	Agent    string    `json:"agent"`
	Turn     int       `json:"turn"`
	Kind     string    `json:"kind"`
	Status   string    `json:"status"`
	Seconds  float64   `json:"seconds"`
	Tokens   int       `json:"tokens"`
	Cached   int       `json:"cached"`
	Output   int       `json:"output"`
	Calls    int       `json:"calls"`
	Findings []finding `json:"findings"`
	Semantic semantic  `json:"semantic"`
	last     time.Time
}

func (t *task) add(f finding) {
	for i, old := range t.Findings {
		if old.Code == f.Code {
			t.Findings[i] = f
			return
		}
	}
	t.Findings = append(t.Findings, f)
}

func request(m message) bool {
	return m.Role == "user" && !m.System && !m.Compact && m.Subtype != "tool_result" && strings.TrimSpace(m.Content) != ""
}

// Ignore a leading fragment when the start of a turn is outside the API window.
func evaluate(s session, rows []message) []task {
	var starts []int
	for i, m := range rows {
		if request(m) {
			starts = append(starts, i)
		}
	}
	var result []task
	for i, begin := range starts {
		end := len(rows)
		if i+1 < len(starts) {
			end = starts[i+1]
		}
		turn := max(0, s.Turns-len(starts)) + i + 1
		result = append(result, assess(s, turn, rows[begin:end]))
	}
	return result
}

type series struct {
	lastFailure    [32]byte
	failures       int
	since          time.Time
	reads          map[[32]byte]int
	duplicateChars int
	duplicateCalls int
}

func assess(s session, turn int, rows []message) task {
	first := rows[0]
	prompt := strings.ToLower(strings.TrimSpace(first.Content))
	t := task{ID: s.ID, Agent: s.Agent, Turn: turn, Kind: classify(prompt), Status: "已收到请求", Findings: []finding{}, last: first.Time}
	if turn == 1 {
		t.promptAdvice(prompt, first.Ordinal)
	}
	readonly := readOnly.MatchString(prompt)
	seenUsage := map[string]bool{}
	seenTools := map[string]bool{}
	var seq series
	var testEvidence bool
	for _, m := range rows {
		if m.Time.After(t.last) {
			t.last = m.Time
		}
		if m.Compact {
			seq = series{}
			continue
		}
		if m.ClaudeID == "" || !seenUsage[m.ClaudeID] {
			u := m.Usage
			t.Tokens += u.Input + u.Read + u.Write + u.Output
			t.Cached += u.Read
			t.Output += u.Output
			if m.ClaudeID != "" && u != (usage{}) {
				seenUsage[m.ClaudeID] = true
			}
		}
		for _, c := range m.Tools {
			if c.ID != "" && seenTools[c.ID] {
				continue
			}
			seenTools[c.ID] = true
			t.Calls++
			t.Status = "已调用工具"
			for _, e := range c.Events {
				if e.Time.After(t.last) {
					t.last = e.Time
				}
			}
			failed := failure(c)
			if writeTool(c) {
				seq.reads = nil
				testEvidence = false
				if readonly && !failed {
					t.add(finding{"scope", "产出", "warn", "只读任务出现写操作", "用户明确限制修改，本轮出现编辑或写入调用。", "暂停后续写入，核对实际差异和原始授权范围。", m.Ordinal, ""})
				}
			}
			if c.Category == "Bash" && testCommand.MatchString(c.shell()) {
				testEvidence = !failed && hasTestResult(c.Result)
			}
			t.observe(&seq, c, m.Ordinal, failed)
		}
		if m.Role == "assistant" && !m.System && !(s.Agent == "codex" && m.Thinking) && len(m.Tools) == 0 && strings.TrimSpace(m.Content) != "" {
			t.Status = "已有回复"
			if passedClaim.MatchString(m.Content) && !testEvidence {
				t.add(finding{"verification", "产出", "tip", "测试结论缺少本轮执行证据", "回复提到测试通过，未观察到可匹配的测试命令和结果。", "核对 CI 记录或本次测试输出，已有证据时无需重跑。", m.Ordinal, ""})
			}
		}
	}
	if !first.Time.IsZero() {
		t.Seconds = max(0, t.last.Sub(first.Time).Seconds())
	}
	last := rows[len(rows)-1]
	t.budgets(prompt, last.Ordinal)
	t.Semantic = selfReview(s.Agent, first, last)
	t.addSuggestions()
	return t
}

var (
	readOnly        = regexp.MustCompile(`(?i)(?:^|[，。！,\s])(?:请|仅|本次|保持)?只读(?:检查|调查|分析|排查|模式|审查|评审|查看|查询|[，。！,\s]|$)|只(看|查|分析|调查|讨论|评审|审查)[，。！,\s]|(?:不要|不许|禁止|别|不允许)(?:直接|再|做任何)?(?:改|修改|写入|编辑|动代码)|\bread[ -]only(?:\s+(?:review|mode|inspection)|[.,!]|$)|\b(do not|don't|never) (edit|write|modify|change)\b`)
	testCommand     = regexp.MustCompile(`(?i)(?:^|&&\s*|;\s*)(?:python3? -m )?(go test|pytest|unittest|cargo test|npm (run )?test|pnpm (run )?test|yarn test|make test|vitest|jest|mvn test)\b`)
	passedGoPackage = regexp.MustCompile(`(?m)^ok[ \t]+`)
	badTest         = regexp.MustCompile(`(?i)\bFAIL(ED)?\b|exit(ed with)? code:? [1-9]`)
	passedClaim     = regexp.MustCompile(`(?i)(单元测试|单测|测试|回归)(已|全部|均|都|全都|均已|已全部|\s)*通过|\b(all )?tests? (have )?passed\b`)
	reading         = regexp.MustCompile(`^(cat|head|tail|sed|less|wc|nl)\s`)
)

func hasTestResult(output string) bool {
	if output == "" || badTest.MatchString(output) {
		return false
	}
	// go test can report tested and untested packages together.
	return !strings.Contains(output, "[no test files]") || passedGoPackage.MatchString(output)
}

func (c tool) shell() string {
	if len(c.Commands) > 0 {
		return strings.Join(c.Commands, " && ")
	}
	raw := c.Input
	var args struct{ Cmd, Command string }
	if json.Unmarshal([]byte(raw), &args) == nil {
		if args.Cmd != "" {
			return strings.TrimSpace(args.Cmd)
		}
		return strings.TrimSpace(args.Command)
	}
	return strings.TrimSpace(raw)
}
func writeTool(c tool) bool {
	switch strings.ToLower(c.Name) {
	case "edit", "write", "multiedit", "apply_patch", "write_file", "edit_file":
		return true
	}
	return c.Category == "Edit" || c.Category == "Write" || (c.Name == "exec" && strings.Contains(c.Input, "tools.apply_patch("))
}
func failure(c tool) bool {
	for _, e := range c.Events {
		switch e.Status {
		case "error", "errored", "denied", "failed":
			return true
		}
	}
	return (c.Category == "Bash" || c.Name == "exec_command" || c.Name == "exec") && isBashFailure(c.Result)
}

// Read tool aliases and repeated-output accounting ported from agent-cost
// (248895f, src/agent_cost/analyze.py, MIT). Also match the input and reset
// after writes or compaction. Never equate character counts with billed tokens.
func readTool(c tool) bool {
	switch strings.ToLower(strings.ReplaceAll(c.Name, "-", "_")) {
	case "read", "cat", "view_file", "read_file", "fileread", "readfile", "open_file":
		return true
	}
	return c.Category == "Bash" && reading.MatchString(c.shell())
}

func (t *task) observe(seq *series, c tool, ordinal int, failed bool) {
	key := sha256.Sum256([]byte(c.Name + "\x00" + c.Input))
	if failed && c.Input != "" && c.Input != "{}" {
		if seq.lastFailure != key || seq.failures == 0 {
			seq.since = t.last
			seq.failures = 0
			seq.lastFailure = key
		}
		seq.failures++
		if seq.failures >= 3 {
			t.add(finding{"retry_failure", "使用方式", "warn", "相同操作连续失败", fmt.Sprintf("连续 %d 次调用的工具和参数一致，结果均包含错误信号。", seq.failures), "先查权限、路径或运行环境，条件改变后再重试。", ordinal, ""})
			if span := int(t.last.Sub(seq.since).Seconds()); span >= 90 {
				t.add(finding{"retry_time", "耗时", "warn", "失败重试持续较久", fmt.Sprintf("从首个失败到最近一次相同调用跨越 %d 秒，包含可能的等待。", span), "先确认是否在等待外部条件。若没有，停止原样重试并定位根因。", ordinal, ""})
			}
		}
		return
	}
	seq.failures = 0
	if c.Input == "" || c.Input == "{}" || !readTool(c) {
		return
	}
	d := c.digest
	if len(c.Result) >= 4096 {
		d = digest{sha256.Sum256([]byte(c.Result)), utf8.RuneCountInString(c.Result)}
	}
	if d.chars < 4096 {
		return
	}
	fingerprint := sha256.Sum256(append(key[:], d.sum[:]...))
	if seq.reads == nil {
		seq.reads = make(map[[32]byte]int)
	}
	seq.reads[fingerprint]++
	if seq.reads[fingerprint] > 1 {
		seq.duplicateChars += d.chars
		seq.duplicateCalls++
		t.add(finding{"duplicate_output", "Token", "tip", "大段读取结果重复", fmt.Sprintf("相同参数再次返回相同内容，共 %d 次重复，涉及 %d 个字符。", seq.duplicateCalls, seq.duplicateChars), "确认是否在复核变更。若上下文仍有效，复用前次结果或只取目标行。", ordinal, ""})
	}
}

var (
	timeLimit  = regexp.MustCompile(`(?:限时|耗时不超过|请在|时间控制在|最多用)\s*([1-9][0-9]{0,5})\s*(秒|分钟)|([1-9][0-9]{0,5})\s*(秒|分钟)内(?:完成|交付|给出|返回|答复|搞定)`)
	tokenLimit = regexp.MustCompile(`(?i)(?:最多|不超过|上限|控制在|预算)[:：\s]*([1-9][0-9]{0,7})\s*(万|k)?\s*tokens?\b`)
)

func (t *task) budgets(prompt string, ordinal int) {
	if parts := timeLimit.FindStringSubmatch(prompt); parts != nil {
		limit, _ := strconv.Atoi(parts[1] + parts[3])
		if parts[2]+parts[4] == "分钟" {
			limit *= 60
		}
		if t.Seconds > float64(limit) {
			t.add(finding{"time_budget", "耗时", "warn", "活动跨度超过给定时限", fmt.Sprintf("首末事件相隔 %.2f 秒，提问中的时限为 %d 秒。", t.Seconds, limit), "区分工具运行和外部等待，先给出已有结果与剩余工作。", ordinal, ""})
		}
	}
	if parts := tokenLimit.FindStringSubmatch(prompt); parts != nil {
		limit, _ := strconv.Atoi(parts[1])
		switch parts[2] {
		case "万":
			limit *= 10000
		case "k":
			limit *= 1000
		}
		if t.Tokens > limit {
			t.add(finding{"token_budget", "Token", "warn", "本轮用量超过提问中的预算", fmt.Sprintf("记录 %d 个 Token（含缓存），给定预算 %d。", t.Tokens, limit), "核实预算是否包含缓存，收窄下一次工具输出。", ordinal, ""})
		}
	}
}
