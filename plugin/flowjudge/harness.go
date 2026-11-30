package flowjudge

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/alexedtionweb/niro-stream"
)

// Check judges one step result. Return zero or more failures.
type Check func(StepResult) []Failure

// Failure is one check miss on a step.
type Failure struct {
	Check  string
	Detail string
}

// Flow is a named multi-step validation script.
type Flow struct {
	Name  string
	Steps []Step
}

// Step is one turn in a flow.
//
// Prefer Agent+Input with [WithAgentRunner] for ARDL desks. Otherwise set
// System/User for a raw provider turn (prompt-level harness).
//
// Quality is judged by the LLM when [WithJudge] is set — do not encode product
// language rules as Checks. Checks are for infra only (empty, latency).
type Step struct {
	Name string

	// Agent path (ADSL / custom runner).
	Agent string
	Input map[string]any

	// Raw LLM path.
	System string
	User   string

	// Mode for the AI judge: "human" (default) or "peer".
	Mode string

	// Label appended into shared history as "Label: text" after the step.
	// Defaults to Agent name, else Name.
	As string

	// Append this line to history before the turn (e.g. human utterance).
	HistoryAppend string

	Checks     []Check
	SkipJudge  bool // skip AI judge even when WithJudge is set
	MaxLatency time.Duration
	Options    niro.Options // optional per-step override
}

// StepResult is what mechanical checks see.
type StepResult struct {
	Name         string
	Agent        string
	Text         string
	PreviousText string
	Latency      time.Duration
	History      []string
}

// StepReport is the outcome of one step.
type StepReport struct {
	Name     string
	Agent    string
	Text     string
	Latency  time.Duration
	Failures []Failure
	Judge    *Verdict
}

// Passed reports whether the step had no failures.
func (s StepReport) Passed() bool { return len(s.Failures) == 0 }

// Report is the full flow outcome.
type Report struct {
	Name  string
	Steps []StepReport
}

// Passed is true when every step passed.
func (r Report) Passed() bool {
	for _, s := range r.Steps {
		if !s.Passed() {
			return false
		}
	}
	return true
}

// FailureCount totals check failures.
func (r Report) FailureCount() int {
	n := 0
	for _, s := range r.Steps {
		n += len(s.Failures)
	}
	return n
}

// String summarizes the report for logs/CI.
func (r Report) String() string {
	var b strings.Builder
	status := "PASS"
	if !r.Passed() {
		status = "FAIL"
	}
	fmt.Fprintf(&b, "%s flow=%s steps=%d fails=%d\n", status, r.Name, len(r.Steps), r.FailureCount())
	for _, s := range r.Steps {
		st := "PASS"
		if !s.Passed() {
			st = "FAIL"
		}
		fmt.Fprintf(&b, "  %s %s lat=%s", st, s.Name, s.Latency.Round(time.Millisecond))
		if s.Judge != nil {
			fmt.Fprintf(&b, " judge=%d %q", s.Judge.Score, s.Judge.Summary)
		}
		fmt.Fprintf(&b, " text=%q\n", truncate(s.Text, 100))
		for _, f := range s.Failures {
			fmt.Fprintf(&b, "    - %s: %s\n", f.Check, f.Detail)
		}
		if s.Judge != nil {
			for _, issue := range s.Judge.Issues {
				fmt.Fprintf(&b, "    - judge: %s\n", issue)
			}
		}
	}
	return b.String()
}

func truncate(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

// AgentTurn is the result of an [AgentRunner] call.
type AgentTurn struct {
	Text    string
	Latency time.Duration
}

// AgentRunner runs one agent turn (e.g. ADSL Runtime.RunAgent + Collect).
type AgentRunner interface {
	RunTurn(ctx context.Context, agentID string, input map[string]any, history []niro.Message) (AgentTurn, error)
}

// AgentRunnerFunc adapts a function to [AgentRunner].
type AgentRunnerFunc func(ctx context.Context, agentID string, input map[string]any, history []niro.Message) (AgentTurn, error)

// RunTurn implements [AgentRunner].
func (f AgentRunnerFunc) RunTurn(ctx context.Context, agentID string, input map[string]any, history []niro.Message) (AgentTurn, error) {
	return f(ctx, agentID, input, history)
}

// Harness runs flows against a provider and/or agent runner.
type Harness struct {
	provider niro.Provider
	model    string
	opts     niro.Options
	agents   AgentRunner
	judge    JudgeConfig
}

// Option configures a [Harness].
type Option func(*Harness)

// WithModel sets the default model id for raw provider turns / judge fallback.
func WithModel(model string) Option {
	return func(h *Harness) { h.model = model }
}

// WithOptions sets default generation options for raw provider turns.
func WithOptions(opts niro.Options) Option {
	return func(h *Harness) { h.opts = opts }
}

// WithAgentRunner enables Step.Agent / [Harness.Simulate] execution.
func WithAgentRunner(r AgentRunner) Option {
	return func(h *Harness) { h.agents = r }
}

// WithJudge enables LLM-as-judge self-validation (preferred quality path).
func WithJudge(cfg JudgeConfig) Option {
	return func(h *Harness) { h.judge = cfg }
}

// New builds a harness.
func New(provider niro.Provider, opts ...Option) *Harness {
	h := &Harness{provider: provider}
	for _, o := range opts {
		o(h)
	}
	return h
}

// Run executes all steps sequentially, sharing a text history transcript.
func (h *Harness) Run(ctx context.Context, flow Flow) (Report, error) {
	if h == nil {
		return Report{}, fmt.Errorf("flowjudge: nil harness")
	}
	rep := Report{Name: flow.Name, Steps: make([]StepReport, 0, len(flow.Steps))}
	historyLines := make([]string, 0, 32)
	var historyMsgs []niro.Message
	var prevText string

	for _, step := range flow.Steps {
		if step.HistoryAppend != "" {
			historyLines = append(historyLines, step.HistoryAppend)
			historyMsgs = append(historyMsgs, niro.UserText(step.HistoryAppend))
		}

		sr, text, _, err := h.runStep(ctx, step, historyLines, historyMsgs, prevText)
		if err != nil {
			return rep, fmt.Errorf("flowjudge: step %q: %w", step.Name, err)
		}
		rep.Steps = append(rep.Steps, sr)
		prevText = text

		label := step.As
		if label == "" {
			label = step.Agent
		}
		if label == "" {
			label = step.Name
		}
		if i := strings.LastIndex(label, "/"); i >= 0 {
			label = label[i+1:]
		}
		line := label + ": " + Spoken(text)
		historyLines = append(historyLines, line)
		historyMsgs = append(historyMsgs, niro.AssistantText(Spoken(text)))
	}
	return rep, nil
}

func (h *Harness) runStep(
	ctx context.Context,
	step Step,
	historyLines []string,
	historyMsgs []niro.Message,
	prevText string,
) (StepReport, string, time.Duration, error) {
	var (
		text string
		lat  time.Duration
		err  error
	)

	switch {
	case step.Agent != "":
		if h.agents == nil {
			return StepReport{}, "", 0, fmt.Errorf("agent %q set but no AgentRunner", step.Agent)
		}
		in := step.Input
		if in == nil {
			in = map[string]any{}
		}
		turn, e := h.agents.RunTurn(ctx, step.Agent, in, append([]niro.Message(nil), historyMsgs...))
		text, lat, err = turn.Text, turn.Latency, e
	default:
		if h.provider == nil {
			return StepReport{}, "", 0, fmt.Errorf("no provider for raw step")
		}
		text, lat, err = h.generate(ctx, step, historyLines)
	}
	if err != nil {
		return StepReport{}, "", 0, err
	}

	result := StepResult{
		Name:         step.Name,
		Agent:        step.Agent,
		Text:         text,
		PreviousText: prevText,
		Latency:      lat,
		History:      append([]string(nil), historyLines...),
	}
	checks := step.Checks
	if len(checks) == 0 {
		checks = InfraDefaults()
	}
	if step.MaxLatency > 0 {
		checks = append(checks, LatencyUnder(step.MaxLatency))
	}

	var fails []Failure
	for _, c := range checks {
		if c == nil {
			continue
		}
		fails = append(fails, c(result)...)
	}

	sr := StepReport{
		Name:     step.Name,
		Agent:    step.Agent,
		Text:     text,
		Latency:  lat,
		Failures: fails,
	}

	useJudge := !step.SkipJudge && h.wantsJudge()
	if useJudge {
		mode := step.Mode
		if mode == "" {
			mode = "human"
		}
		label := step.As
		if label == "" {
			label = step.Agent
		}
		if label == "" {
			label = step.Name
		}
		if i := strings.LastIndex(label, "/"); i >= 0 {
			label = label[i+1:]
		}
		v, jerr := h.JudgeTurn(ctx, mode, label, Spoken(text), historyLines)
		if jerr != nil {
			return sr, text, lat, jerr
		}
		sr.Judge = &v
		if !v.Pass {
			sr.Failures = append(sr.Failures, Failure{Check: "ai_judge", Detail: v.Summary})
		}
	}
	return sr, text, lat, nil
}

func (h *Harness) wantsJudge() bool {
	if h == nil {
		return false
	}
	// Explicit WithJudge, or any non-empty judge fields.
	if h.judge.Provider != nil || h.judge.Model != "" || h.judge.Rubric != "" {
		return true
	}
	return false
}

func (h *Harness) generate(ctx context.Context, step Step, historyLines []string) (string, time.Duration, error) {
	opts := h.opts
	if step.Options.MaxTokens != 0 || step.Options.Temperature != nil || step.Options.ThinkingBudget != nil {
		opts = step.Options
	}
	sys := step.System
	if len(historyLines) > 0 {
		sys = strings.TrimSpace(sys) + "\n\nRecent:\n" + strings.Join(historyLines, "\n")
	}
	user := step.User
	if user == "" {
		user = "Proceed."
	}
	req := &niro.Request{
		Model:        h.model,
		SystemPrompt: sys,
		Messages:     []niro.Message{niro.UserText(user)},
		Options:      opts,
	}
	t0 := time.Now()
	stream, err := h.provider.Generate(ctx, req)
	if err != nil {
		return "", 0, err
	}
	var b strings.Builder
	for stream.Next(ctx) {
		fr := stream.Frame()
		if fr.Kind == niro.KindText {
			b.WriteString(fr.Text)
		}
	}
	if err := stream.Err(); err != nil {
		return "", time.Since(t0), err
	}
	return strings.TrimSpace(b.String()), time.Since(t0), nil
}
