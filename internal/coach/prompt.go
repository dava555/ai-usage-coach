package coach

import (
	"regexp"
	"strings"
)

// Adapted from Prompt Sensei ea1e381, scripts/lib/coaching.ts, Apache-2.0.
// Map task-specific coaching priorities to a narrow set of Chinese/English
// requests. Only standalone, underspecified starting prompts trigger advice.
var (
	debug  = regexp.MustCompile(`(?i)排查|故障|报错|失败|修复|调试|debug|fix|error|bug`)
	code   = regexp.MustCompile(`(?i)实现|开发|重构|改造|优化|修改|implement|refactor|optimize`)
	review = regexp.MustCompile(`(?i)评审|审查|review`)
	vague  = regexp.MustCompile(`(?i)^(?:请|请你)?(?:帮我)?(?:优化|修改|重构|修复|排查|解决|分析|看看|检查|评审|审查|改)(?:一下|下)?(?:这个|这段|整个|当前|这个项目的)?(?:代码|项目|问题|报错|错误|bug|故障|接口|系统)?[啊吧。.!！?？\s]*$|^(?:please )?(fix|improve|optimize|review|refactor) (this|it|the (bug|project|code))[.!?]*$`)
)

func classify(text string) string {
	switch {
	case review.MatchString(text):
		return "评审"
	case debug.MatchString(text):
		return "排障"
	case strings.Contains(text, "重构") || strings.Contains(text, "refactor"):
		return "重构"
	case code.MatchString(text):
		return "开发"
	case readOnly.MatchString(text):
		return "只读调查"
	default:
		return "一般任务"
	}
}
func (t *task) promptAdvice(prompt string, ordinal int) {
	if !vague.MatchString(prompt) {
		return
	}
	advice := "补充目标对象和判断完成的标准，例如需要比较哪两项指标。"
	switch t.Kind {
	case "排障":
		advice = "补充预期行为、实际结果和最小报错片段，避免扩大排查范围。"
	case "开发", "重构":
		advice = "说明要优化的指标、允许修改的范围和验收方法。"
	case "评审":
		advice = "标明要检查的改动和最关心的风险。"
	}
	t.add(finding{"prompt", "使用方式", "tip", "任务目标可能不够具体", "首个可见请求没有明确对象或验收标准。若已有上下文可忽略。", advice, ordinal, ""})
}
