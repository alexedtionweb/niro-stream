package flowjudge

import (
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"
)

var voiceTagRe = regexp.MustCompile(`^\[[^\[\]]{1,64}\]\s*`)

// Spoken strips an optional leading voice tag for content checks / judging.
func Spoken(text string) string {
	return strings.TrimSpace(voiceTagRe.ReplaceAllString(strings.TrimSpace(text), ""))
}

func wordCount(s string) int {
	n := 0
	in := false
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			if !in {
				n++
				in = true
			}
		} else {
			in = false
		}
	}
	return n
}

// NotEmpty fails when spoken text is empty.
func NotEmpty() Check {
	return func(r StepResult) []Failure {
		if Spoken(r.Text) == "" {
			return []Failure{{Check: "not_empty", Detail: "empty reply"}}
		}
		return nil
	}
}

// MaxWords fails when spoken word count exceeds n (optional infra gate).
func MaxWords(n int) Check {
	return func(r StepResult) []Failure {
		w := wordCount(Spoken(r.Text))
		if w > n {
			return []Failure{{Check: "max_words", Detail: fmt.Sprintf("%d words > %d", w, n)}}
		}
		return nil
	}
}

// LatencyUnder fails when step latency exceeds d.
func LatencyUnder(d time.Duration) Check {
	return func(r StepResult) []Failure {
		if d > 0 && r.Latency > d {
			return []Failure{{Check: "latency", Detail: fmt.Sprintf("%s > %s", r.Latency, d)}}
		}
		return nil
	}
}

// InfraDefaults is the only automatic mechanical gate: non-empty reply.
// Product quality belongs to the AI judge ([WithJudge] / [Harness.Simulate]).
func InfraDefaults() []Check {
	return []Check{NotEmpty()}
}

// DeskDefaults is an alias of [InfraDefaults] kept for older call sites.
func DeskDefaults() []Check { return InfraDefaults() }
