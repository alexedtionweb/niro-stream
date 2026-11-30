package flowjudge

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/alexedtionweb/niro-stream"
)

// VoiceRoomRubric is the default LLM-as-judge brief for multi-agent voice desks.
const VoiceRoomRubric = `You are a STRICT QA judge for a LIVE multi-agent VOICE room (humans hear TTS).
Judge ONLY the latest agent utterance. Prefer FAIL when unsure.
Respect Turn mode exactly:
- mode=human: agent SHOULD address the human and answer them. Do NOT fail for opening with the human name.
- mode=peer: agent must address ONE teammate (not the human). Fail if it opens with / talks to the human.

ALWAYS fail when:
- mode=peer and the line addresses the human.
- Near-echo / paraphrase / copy of the immediately previous agent line (same claim or sentence skeleton).
- Machine ids, who=/agents= dumps, tool markup, or room roll-call.
- Invented board/P0/sprint facts not grounded in the transcript.
- Wrong language vs the newest human line.
- Empty, or clearly too long for one spoken breath (>~30 words).

Pass only if natural, correct address for the mode, non-echo, and speakable.
JSON only: {"pass":true|false,"score":0-10,"issues":["..."],"summary":"one line"}`

// JudgeConfig configures the AI self-validator.
type JudgeConfig struct {
	Provider niro.Provider // defaults to harness provider
	Model    string
	Rubric   string // defaults to VoiceRoomRubric
	Options  niro.Options
}

// Verdict is the LLM judge outcome for one turn or a whole call.
type Verdict struct {
	Pass    bool     `json:"pass"`
	Score   int      `json:"score"`
	Issues  []string `json:"issues"`
	Summary string   `json:"summary"`
	Raw     string   `json:"-"`
	Latency time.Duration
}

// JudgeTurn asks the judge model to score one agent utterance in room context.
func (h *Harness) JudgeTurn(ctx context.Context, mode string, speaker string, utterance string, transcript []string) (Verdict, error) {
	if h == nil {
		return Verdict{}, fmt.Errorf("flowjudge: nil harness")
	}
	jc := h.judge
	p := jc.Provider
	if p == nil {
		p = h.provider
	}
	if p == nil {
		return Verdict{}, fmt.Errorf("flowjudge: judge needs a provider")
	}
	rubric := jc.Rubric
	if rubric == "" {
		rubric = VoiceRoomRubric
	}
	model := jc.Model
	if model == "" {
		model = h.model
	}
	opts := jc.Options
	if opts.MaxTokens == 0 {
		opts.MaxTokens = 180
	}
	if opts.Temperature == nil {
		t := 0.0
		opts.Temperature = &t
	}
	if opts.ThinkingBudget == nil {
		z := 0
		opts.ThinkingBudget = &z
	}

	var b strings.Builder
	b.WriteString(rubric)
	b.WriteString("\n\nIMPORTANT Turn mode=")
	b.WriteString(mode)
	if mode == "human" {
		b.WriteString(" (addressing the human is correct)")
	} else if mode == "peer" {
		b.WriteString(" (must address a teammate; human address = fail)")
	}
	b.WriteString("\nSpeaker: ")
	b.WriteString(speaker)
	b.WriteString("\nUtterance: ")
	b.WriteString(utterance)
	b.WriteString("\n\nTranscript:\n")
	if len(transcript) == 0 {
		b.WriteString("(empty)\n")
	} else {
		for _, line := range transcript {
			b.WriteString("- ")
			b.WriteString(line)
			b.WriteString("\n")
		}
	}
	b.WriteString("\nJSON only.")

	t0 := time.Now()
	text, err := h.complete(ctx, p, model, opts, "Judge the turn.", b.String())
	if err != nil {
		return Verdict{}, err
	}
	v, err := parseVerdict(text)
	v.Raw = text
	v.Latency = time.Since(t0)
	return v, err
}

// JudgeCall scores the whole simulated conversation.
func (h *Harness) JudgeCall(ctx context.Context, transcript []string) (Verdict, error) {
	rubric := `You are a QA judge for a full multi-agent voice call transcript.
Score whether the conversation felt coherent, natural, on-language, and free of tool/id leaks or agent echo loops.
JSON only: {"pass":true|false,"score":0-10,"issues":["..."],"summary":"one line"}`
	if h.judge.Rubric != "" {
		rubric = h.judge.Rubric + "\n\nNow judge the FULL call, not a single turn."
	}
	jc := h.judge
	p := jc.Provider
	if p == nil {
		p = h.provider
	}
	if p == nil {
		return Verdict{}, fmt.Errorf("flowjudge: judge needs a provider")
	}
	model := jc.Model
	if model == "" {
		model = h.model
	}
	opts := jc.Options
	if opts.MaxTokens == 0 {
		opts.MaxTokens = 220
	}
	if opts.Temperature == nil {
		t := 0.0
		opts.Temperature = &t
	}
	if opts.ThinkingBudget == nil {
		z := 0
		opts.ThinkingBudget = &z
	}
	var b strings.Builder
	b.WriteString(rubric)
	b.WriteString("\n\nFull transcript:\n")
	for _, line := range transcript {
		b.WriteString("- ")
		b.WriteString(line)
		b.WriteString("\n")
	}
	b.WriteString("\nJSON only.")
	t0 := time.Now()
	text, err := h.complete(ctx, p, model, opts, "Judge the call.", b.String())
	if err != nil {
		return Verdict{}, err
	}
	v, err := parseVerdict(text)
	v.Raw = text
	v.Latency = time.Since(t0)
	return v, err
}

func parseVerdict(raw string) (Verdict, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return Verdict{}, fmt.Errorf("empty judge response")
	}
	// Strip optional ```json fences.
	if i := strings.Index(s, "{"); i >= 0 {
		if j := strings.LastIndex(s, "}"); j > i {
			s = s[i : j+1]
		}
	}
	var v Verdict
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		return Verdict{Pass: false, Score: 0, Issues: []string{"judge_parse"}, Summary: raw, Raw: raw}, nil
	}
	return v, nil
}

func (h *Harness) complete(ctx context.Context, p niro.Provider, model string, opts niro.Options, system, user string) (string, error) {
	req := &niro.Request{
		Model:        model,
		SystemPrompt: system,
		Messages:     []niro.Message{niro.UserText(user)},
		Options:      opts,
	}
	stream, err := p.Generate(ctx, req)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for stream.Next(ctx) {
		fr := stream.Frame()
		if fr.Kind == niro.KindText {
			b.WriteString(fr.Text)
		}
	}
	if err := stream.Err(); err != nil {
		return "", err
	}
	return strings.TrimSpace(b.String()), nil
}
