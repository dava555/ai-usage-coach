// Adapted from AgentsView v0.53.0 internal/signals/toolhealth.go.
// Copyright (c) 2026 Kenn Software LLC. MIT, see third_party/agentsview/LICENSE.
// Only the command-output heuristics are used. A nonzero exit alone is ambiguous.
package coach

import (
	"regexp"
	"strings"
)

var (
	goRoutineRe  = regexp.MustCompile(`goroutine \d+`)
	exitStatusRe = regexp.MustCompile(
		`exit (?:status|code) ([1-9]\d*)`,
	)
)

func isBashFailure(content string) bool {
	if strings.Contains(content, "command not found") {
		return true
	}
	if strings.Contains(content, "Permission denied") {
		return true
	}
	if strings.Contains(
		content,
		"Traceback (most recent call last)",
	) {
		return true
	}
	if goRoutineRe.MatchString(content) {
		return true
	}
	if hasJSStackTrace(content) {
		return true
	}
	if exitStatusRe.MatchString(content) {
		return hasErrorCompanion(content)
	}
	return false
}

// hasJSStackTrace returns true when content has 3+ consecutive
// lines starting with "  at ".
func hasJSStackTrace(content string) bool {
	consecutive := 0
	for line := range strings.SplitSeq(content, "\n") {
		if strings.HasPrefix(line, "  at ") {
			consecutive++
			if consecutive >= 3 {
				return true
			}
		} else {
			consecutive = 0
		}
	}
	return false
}

// hasErrorCompanion checks for error indicators that elevate a
// non-zero exit code into a real failure.
func hasErrorCompanion(content string) bool {
	companions := []string{
		"command not found",
		"No such file",
		"Permission denied",
		"fatal:",
		"panic:",
	}
	for _, c := range companions {
		if strings.Contains(content, c) {
			return true
		}
	}
	// Stack trace patterns also count as companions.
	if strings.Contains(
		content,
		"Traceback (most recent call last)",
	) {
		return true
	}
	if goRoutineRe.MatchString(content) {
		return true
	}
	return hasJSStackTrace(content)
}
