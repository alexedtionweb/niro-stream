package tools

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/alexedtionweb/niro-stream"
)

// HandoffSignal is returned by a tool handler to signal handoff to another agent or workflow.
// Handoff is a tool like any other: the model calls the handoff tool with a target; the handler
// returns HandoffSignal{Target: "name"}; the tool loop emits a KindCustom handoff frame and
// exits without adding a tool result. The runner (e.g. DSL RunHandoff) then runs the target.
// Use this instead of encoding handoff in result content.
type HandoffSignal struct {
	Target string // Agent or workflow name to hand off to
}

func (HandoffSignal) Error() string { return niro.CustomHandoff }

// ToolExecutor defines how to execute a tool call.
type ToolExecutor interface {
	// Execute runs the named tool with the given arguments and returns the result.
	// The executor should handle errors appropriately (e.g. tool not found, execution failure)
	Execute(ctx context.Context, name string, args json.RawMessage) (string, error)
}

// ToolExecutorFunc adapts a function to ToolExecutor interface.
type ToolExecutorFunc func(ctx context.Context, name string, args json.RawMessage) (string, error)

func (f ToolExecutorFunc) Execute(ctx context.Context, name string, args json.RawMessage) (string, error) {
	return f(ctx, name, args)
}

// ToolLoop manages automatic tool calling loops.
// It reads tool call frames from a stream, executes them, and returns a new stream
// with the results integrated. Only provider-native tool call frames are executed.
type ToolLoop struct {
	executor ToolExecutor
	opts     ToolStreamOptions
}

// ToolStreamOptions controls automatic tool execution behavior.
type ToolStreamOptions struct {
	MaxRounds       int
	Parallel        bool
	EmitToolResults bool
	ToolTimeout     time.Duration
	StreamBuffer    int
	// MaxToolResultChars caps each tool result before it is fed back to the model.
	// 0 uses DefaultMaxToolResultChars. Negative disables truncation.
	MaxToolResultChars int
	// MaxContextChars is a soft budget for Messages+SystemPrompt chars before each
	// Generate. Older tool results are truncated first, then older messages dropped.
	// 0 disables fitting. Rough guide: context_window_tokens * 3.
	MaxContextChars int
	// Approver is an optional human-in-the-loop gate.
	// When set, every tool call is passed to Approver.Approve before execution.
	// A nil Approver means all calls proceed without review.
	Approver ToolApprover
	// RequireToolCall enforces tool use when tools are offered. If the model
	// answers with plain text (common on small local models, especially non-English),
	// the invented text is withheld and the loop retries once with ToolChoiceRequired
	// plus a short nudge. A second skip fails the stream. Enforcement applies only
	// until the first tool round has happened; later rounds may answer in plain text.
	RequireToolCall bool
	// RequireTextWithTools enforces a user-facing text message in any round that
	// emits tool calls (voice/text desks). Tools are held only until the first
	// non-empty text arrives, then start immediately for latency; a silent
	// tool-only round retries once with a short nudge, then fails.
	RequireTextWithTools bool
}

const (
	DefaultMaxRounds          = 8                // default tool loop iterations before giving up
	DefaultToolTimeout        = 30 * time.Second // per-tool execution timeout
	DefaultStreamBuffer       = 16               // channel buffer for tool loop output stream
	DefaultMaxToolResultChars = 1500             // keep tool payloads inside small context windows
)

// DefaultToolStreamOptions returns low-latency defaults.
func DefaultToolStreamOptions() ToolStreamOptions {
	return ToolStreamOptions{
		MaxRounds:          DefaultMaxRounds,
		Parallel:           true,
		EmitToolResults:    true,
		ToolTimeout:        DefaultToolTimeout,
		StreamBuffer:       DefaultStreamBuffer,
		MaxToolResultChars: DefaultMaxToolResultChars,
	}
}

// NewToolLoop creates a ToolLoop with defaults + maxRounds override.
func NewToolLoop(executor ToolExecutor, maxRounds int) *ToolLoop {
	opts := DefaultToolStreamOptions()
	if maxRounds > 0 {
		opts.MaxRounds = maxRounds
	}
	return &ToolLoop{executor: executor, opts: opts}
}

// NewToolLoopWithOptions creates a ToolLoop with explicit options.
func NewToolLoopWithOptions(executor ToolExecutor, opts ToolStreamOptions) *ToolLoop {
	d := DefaultToolStreamOptions()
	if opts.MaxRounds > 0 {
		d.MaxRounds = opts.MaxRounds
	}
	d.Parallel = opts.Parallel
	d.EmitToolResults = opts.EmitToolResults
	if opts.ToolTimeout > 0 {
		d.ToolTimeout = opts.ToolTimeout
	}
	if opts.StreamBuffer > 0 {
		d.StreamBuffer = opts.StreamBuffer
	}
	if opts.MaxToolResultChars != 0 {
		d.MaxToolResultChars = opts.MaxToolResultChars
	}
	d.MaxContextChars = opts.MaxContextChars
	d.Approver = opts.Approver
	d.RequireToolCall = opts.RequireToolCall
	d.RequireTextWithTools = opts.RequireTextWithTools
	return &ToolLoop{executor: executor, opts: d}
}

// GenerateWithTools executes tool loops and preserves streaming output.
func (tl *ToolLoop) GenerateWithTools(ctx context.Context, provider niro.Provider, req *niro.Request) (*niro.Stream, error) {
	if tl == nil || tl.executor == nil {
		return nil, niro.NewError(niro.ErrCodeInvalidRequest, "tool executor is required")
	}
	if req == nil {
		return nil, niro.NewError(niro.ErrCodeInvalidRequest, "request is nil")
	}

	buf := tl.opts.StreamBuffer
	if buf <= 0 {
		buf = DefaultStreamBuffer
	}
	out, em := niro.NewStream(buf)
	go func() {
		defer em.Close()
		if err := tl.run(ctx, provider, req, em); err != nil {
			em.Error(err)
		}
	}()
	return out, nil
}

func (tl *ToolLoop) run(ctx context.Context, provider niro.Provider, req *niro.Request, out *niro.Emitter) error {
	cur := *req
	messages := append([]niro.Message(nil), req.Messages...)

	var lastResp *niro.ResponseMeta
	forceText := false
	// required / function:… are one-shot tool picks — synthesize after the first batch.
	// auto may use multiple tool rounds until the penultimate MaxRounds slot.
	oneShotTools := req.ToolChoice == niro.ToolChoiceRequired ||
		strings.HasPrefix(string(req.ToolChoice), niro.ToolChoiceFuncPrefix)
	enforceTools := tl.opts.RequireToolCall || oneShotTools
	enforceTextWithTools := tl.opts.RequireTextWithTools
	forceToolsRetry := false
	// toolsUsed flips to true once a round has actually executed tools. After
	// that, plain-text rounds are the legitimate final answer and must not be
	// treated as a skipped required tool call.
	toolsUsed := false
	skippedToolRetry := 0
	skippedTextRetry := 0
	for round := 0; round < tl.opts.MaxRounds; round++ {
		messages = fitMessages(messages, tl.opts.MaxContextChars, estimateChars(cur.SystemPrompt)+estimateTools(cur.Tools))
		cur.Messages = messages

		// After the first round relax ToolChoice so the model can produce a
		// final text response instead of being forced into another tool call.
		// Keep Required during an active skip-retry — small models often ignore it
		// once and need the second pass.
		if round > 0 && !forceToolsRetry {
			tc := cur.ToolChoice
			if tc == niro.ToolChoiceRequired || strings.HasPrefix(string(tc), niro.ToolChoiceFuncPrefix) {
				cur.ToolChoice = niro.ToolChoiceAuto
			}
		}
		// Text-only rounds: last round, or after we decided to synthesize.
		// Some providers (Ollama) ignore tool_choice=none and keep emitting
		// tool calls — we must not execute them or the loop never finishes.
		textOnly := forceText || round == tl.opts.MaxRounds-1
		if textOnly {
			cur.ToolChoice = niro.ToolChoiceNone
		}

		stream, err := provider.Generate(ctx, &cur)
		if err != nil {
			return err
		}

		assistantText := make([]byte, 0, 512)
		toolCalls := make([]niro.ToolCall, 0, 2)

		// Parallel streaming dispatch: fire a goroutine for each tool call the
		// moment its KindToolCall frame arrives — before the stream finishes.
		// This overlaps tool execution with the tail of the LLM response,
		// eliminating the "full drain then execute" latency penalty.
		//
		// Provider note: OpenAI and Bedrock emit KindToolCall mid-stream so
		// goroutines fire early. Anthropic emits all tool calls after the last
		// text token (SDK accumulator limitation), so the overlap is smaller
		// but the goroutines still start before the stream channel closes.
		var resultChans []chan niro.ToolResult
		ignoredTools := false // provider emitted tools during a text-only round
		wantTextWithTools := enforceTextWithTools && !textOnly && len(cur.Tools) > 0
		// Keep early parallel dispatch for latency. With RequireTextWithTools we
		// only hold tools until the first non-empty user-facing text arrives —
		// then fire immediately (overlap tool work with the rest of the stream).
		earlyParallel := tl.opts.Parallel
		// Buffer outbound frames until we know whether tools were used, so a
		// skipped required call can be retried without leaking invented text.
		// Only enforced until tools have been used once.
		holdOut := enforceTools && !toolsUsed && !textOnly && len(cur.Tools) > 0
		var pending []niro.Frame
		var pendingToolFrames []niro.Frame
		emit := func(f niro.Frame) error {
			if holdOut {
				pending = append(pending, f)
				return nil
			}
			return out.Emit(ctx, f)
		}
		flushPending := func() error {
			for _, f := range pending {
				if err := out.Emit(ctx, f); err != nil {
					return err
				}
			}
			pending = nil
			return nil
		}
		// startTool emits the call and optionally fires parallel exec.
		startTool := func(call niro.ToolCall, frame niro.Frame) error {
			if err := emit(frame); err != nil {
				return err
			}
			if earlyParallel {
				ch := make(chan niro.ToolResult, 1)
				resultChans = append(resultChans, ch)
				go func(c niro.ToolCall) { ch <- tl.execOne(ctx, c) }(call)
			}
			return nil
		}
		// Release any tools held for a user-facing preamble once text exists.
		releaseHeldTools := func() error {
			if len(pendingToolFrames) == 0 {
				return nil
			}
			held := pendingToolFrames
			pendingToolFrames = nil
			for _, frame := range held {
				if frame.Tool == nil {
					if err := emit(frame); err != nil {
						return err
					}
					continue
				}
				if err := startTool(*frame.Tool, frame); err != nil {
					return err
				}
			}
			return nil
		}

		for stream.Next(ctx) {
			f := stream.Frame()
			if f.Kind == niro.KindText {
				assistantText = append(assistantText, f.Text...)
				if err := emit(f); err != nil {
					return err
				}
				// Text streamed to the user — start any tools that arrived first.
				if wantTextWithTools && strings.TrimSpace(string(assistantText)) != "" {
					if err := releaseHeldTools(); err != nil {
						return err
					}
				}
				continue
			}
			if f.Kind == niro.KindToolCall && f.Tool != nil {
				if textOnly {
					// Ignore — provider ignored tool_choice=none.
					ignoredTools = true
					continue
				}
				call := *f.Tool
				toolCalls = append(toolCalls, call)
				if wantTextWithTools && strings.TrimSpace(string(assistantText)) == "" {
					// No user-facing text yet — hold until preamble streams or round ends.
					pendingToolFrames = append(pendingToolFrames, f)
					continue
				}
				if err := startTool(call, f); err != nil {
					return err
				}
				continue
			}
			if err := emit(f); err != nil {
				return err
			}
		}
		if err := stream.Err(); err != nil {
			return err
		}
		lastResp = stream.Response()

		// Re-emit the inner stream's usage to the outer stream so callers of
		// GenerateWithTools see correct token counts via stream.Usage().
		// KindUsage frames are silently consumed by stream.Next() and never
		// forwarded to out.Emit, so we must re-emit them explicitly here.
		if u := stream.Usage(); u.InputTokens > 0 || u.OutputTokens > 0 || u.TotalTokens > 0 {
			uCopy := u
			if err := emit(niro.Frame{Kind: niro.KindUsage, Usage: &uCopy}); err != nil {
				return err
			}
		}

		text := string(assistantText)

		if len(toolCalls) > 0 && wantTextWithTools && strings.TrimSpace(text) == "" {
			if skippedTextRetry < 1 {
				skippedTextRetry++
				pending = nil
				pendingToolFrames = nil
				messages = append(messages, niro.UserText(
					"When you call a tool, also include a short user-facing message in the same reply (spoken or chat text) before the tool call. Do not call tools silently.",
				))
				continue
			}
			// Second silent round: still run tools so the turn completes.
			// Hard-failing here aborts the whole desk pipe (transcript / speak).
			skippedTextRetry = 0
		}

		if len(toolCalls) == 0 {
			if holdOut {
				if skippedToolRetry < 1 {
					// Provider ignored required/auto tools — withhold invented text and
					// retry. The invented reply is intentionally NOT added to history.
					skippedToolRetry++
					forceToolsRetry = true
					oneShotTools = true
					cur.ToolChoice = niro.ToolChoiceRequired
					pending = nil
					messages = append(messages, niro.UserText(
						"You must call one of the available tools before answering. Do not invent live data or reply with plain text.",
					))
					continue
				}
				return niro.NewError(niro.ErrCodeInvalidRequest, "model skipped required tool call")
			}
			if err := flushPending(); err != nil {
				return err
			}
			if lastResp != nil {
				out.SetResponse(lastResp)
			}
			if textOnly && ignoredTools && strings.TrimSpace(text) == "" {
				return niro.NewErrorf(niro.ErrCodeStreamError, "tool loop exceeded max rounds (%d)", tl.opts.MaxRounds)
			}
			return nil
		}

		// Tool round is committed: record the assistant turn (text + tool calls).
		messages = append(messages, assistantFromRound(text, toolCalls))

		forceToolsRetry = false
		skippedTextRetry = 0
		toolsUsed = true
		if err := flushPending(); err != nil {
			return err
		}
		holdOut = false // committed to this round — don't re-buffer tool frames
		// Preamble already streamed (or holdOut just flushed) — start any still-held tools now.
		if err := releaseHeldTools(); err != nil {
			return err
		}

		// Reserve the final round for text synthesis; earlier auto rounds may keep calling tools.
		if oneShotTools || round >= tl.opts.MaxRounds-2 {
			forceText = true
		}

		// Collect tool results. Parallel mode drains the pre-fired channels;
		// a ctx.Done() case here lets us abort immediately if the caller
		// hangs up (e.g. barge-in on a voice call) without waiting for tools.
		var results []niro.ToolResult
		if earlyParallel && len(resultChans) > 0 {
			results = make([]niro.ToolResult, len(resultChans))
			for i, ch := range resultChans {
				select {
				case r := <-ch:
					results[i] = r
				case <-ctx.Done():
					return ctx.Err()
				}
			}
		} else if tl.opts.Parallel && len(toolCalls) > 1 {
			results = make([]niro.ToolResult, len(toolCalls))
			chans := make([]chan niro.ToolResult, len(toolCalls))
			for i := range toolCalls {
				ch := make(chan niro.ToolResult, 1)
				chans[i] = ch
				go func(c niro.ToolCall, ch chan niro.ToolResult) { ch <- tl.execOne(ctx, c) }(toolCalls[i], ch)
			}
			for i, ch := range chans {
				select {
				case r := <-ch:
					results[i] = r
				case <-ctx.Done():
					return ctx.Err()
				}
			}
		} else {
			results = tl.executeTools(ctx, toolCalls)
		}

		// If any tool returned a handoff signal (HandoffTarget set), emit a KindCustom
		// handoff frame and exit the loop without adding tool results.
		for i := range results {
			tr := results[i]
			if tr.HandoffTarget != "" {
				if err := out.Emit(ctx, niro.Frame{
					Kind:   niro.KindCustom,
					Custom: &niro.ExperimentalFrame{Type: niro.CustomHandoff, Data: tr.HandoffTarget},
				}); err != nil {
					return err
				}
				return nil
			}
		}

		// Group all tool results into a single RoleTool message.
		// Anthropic requires every result for a single assistant turn to appear
		// in one user-turn message. OpenAI and Bedrock providers split
		// multi-part messages during encoding so they are unaffected.
		toolMsgParts := make([]niro.Part, 0, len(results))
		for i := range results {
			tr := results[i]
			tr.Content = truncateChars(tr.Content, tl.opts.MaxToolResultChars)
			toolMsgParts = append(toolMsgParts, niro.Part{
				Kind: niro.KindToolResult,
				Result: &niro.ToolResult{
					CallID:  tr.CallID,
					Content: tr.Content,
					IsError: tr.IsError,
				},
			})
			if tl.opts.EmitToolResults {
				res := tr
				if err := out.Emit(ctx, niro.Frame{Kind: niro.KindToolResult, Result: &res}); err != nil {
					return err
				}
			}
		}
		messages = append(messages, niro.Message{Role: niro.RoleTool, Parts: toolMsgParts})
	}

	return niro.NewErrorf(niro.ErrCodeStreamError, "tool loop exceeded max rounds (%d)", tl.opts.MaxRounds)
}

func assistantFromRound(text string, calls []niro.ToolCall) niro.Message {
	parts := make([]niro.Part, 0, 1+len(calls))
	if text != "" {
		parts = append(parts, niro.Part{Kind: niro.KindText, Text: text})
	}
	for i := range calls {
		call := calls[i]
		parts = append(parts, niro.Part{Kind: niro.KindToolCall, Tool: &call})
	}
	return niro.Message{Role: niro.RoleAssistant, Parts: parts}
}

// executeTools runs calls serially (the parallel path fires goroutines in run()).
// It bails early on context cancellation so a cancelled caller (e.g. voice
// barge-in) doesn't burn resources on tools that will be discarded.
func (tl *ToolLoop) executeTools(ctx context.Context, calls []niro.ToolCall) []niro.ToolResult {
	results := make([]niro.ToolResult, len(calls))
	for i := range calls {
		if err := ctx.Err(); err != nil {
			for j := i; j < len(calls); j++ {
				results[j] = niro.ToolResult{
					CallID:  calls[j].ID,
					Content: err.Error(),
					IsError: true,
				}
			}
			return results
		}
		results[i] = tl.execOne(ctx, calls[i])
	}
	return results
}

func (tl *ToolLoop) execOne(ctx context.Context, call niro.ToolCall) niro.ToolResult {
	// HITL: approval gate runs outside the tool timeout so the human has the
	// full outer context deadline to respond, not the tool execution window.
	if tl.opts.Approver != nil {
		decision, err := tl.opts.Approver.Approve(ctx, call)
		if err != nil {
			return niro.ToolResult{CallID: call.ID, Content: "approval error: " + err.Error(), IsError: true}
		}
		if !decision.Approved {
			reason := decision.Reason
			if reason == "" {
				reason = "tool call was not approved"
			}
			return niro.ToolResult{CallID: call.ID, Content: reason, IsError: true}
		}
	}

	execCtx := ctx
	cancel := func() {}
	if tl.opts.ToolTimeout > 0 {
		execCtx, cancel = context.WithTimeout(ctx, tl.opts.ToolTimeout)
	}
	defer cancel()

	content, err := tl.executor.Execute(execCtx, call.Name, call.Args)
	if err != nil {
		var h HandoffSignal
		if errors.As(err, &h) {
			return niro.ToolResult{CallID: call.ID, HandoffTarget: h.Target}
		}
		return niro.ToolResult{CallID: call.ID, Content: truncateChars(err.Error(), tl.opts.MaxToolResultChars), IsError: true}
	}
	return niro.ToolResult{CallID: call.ID, Content: truncateChars(content, tl.opts.MaxToolResultChars)}
}

// cutAtRuneBoundary returns s[:n] backed up to the nearest UTF-8 rune start so
// multi-byte characters are never split.
func cutAtRuneBoundary(s string, n int) string {
	if n >= len(s) {
		return s
	}
	if n <= 0 {
		return ""
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

func truncateChars(s string, n int) string {
	if n < 0 {
		return s // disabled
	}
	limit := n
	if limit == 0 {
		limit = DefaultMaxToolResultChars
	}
	if len(s) <= limit {
		return s
	}
	if limit < 16 {
		return cutAtRuneBoundary(s, limit)
	}
	// "…[truncated]" is 14 bytes ("…" is 3 bytes in UTF-8).
	return cutAtRuneBoundary(s, limit-14) + "…[truncated]"
}

func estimateChars(s string) int { return len(s) }

func estimateTools(tools []niro.Tool) int {
	n := 0
	for _, t := range tools {
		n += len(t.Name) + len(t.Description) + len(t.Parameters)
	}
	return n
}

func estimateMessageChars(msgs []niro.Message) int {
	n := 0
	for _, m := range msgs {
		for _, p := range m.Parts {
			n += len(p.Text)
			if p.Tool != nil {
				n += len(p.Tool.Name) + len(p.Tool.Args)
			}
			if p.Result != nil {
				n += len(p.Result.Content)
			}
		}
	}
	return n
}

// ContextInputChars converts a model context window (tokens) into a conservative
// char budget for Messages fitting, after reserving completion/thinking tokens.
// Callers must not use this to truncate SystemPrompt.
func ContextInputChars(contextTokens, maxTokens, thinkingTokens int) int {
	if contextTokens <= 0 {
		return 0
	}
	avail := contextTokens - maxTokens - thinkingTokens - 64
	if avail < 256 {
		avail = 256
	}
	// ~2.5 chars/token — safer than *3 for JSON-heavy payloads.
	return avail * 5 / 2
}

// fitMessages keeps the conversation under maxChars (plus reserved overhead).
// Strategy: shrink old tool results, then drop oldest messages (keep the newest).
// Messages are dropped as groups: whenever the oldest message is removed, any
// RoleTool messages that directly follow it are removed too, so the history
// never starts with an orphaned tool result or contains a tool call whose
// result was dropped.
func fitMessages(msgs []niro.Message, maxChars, reserved int) []niro.Message {
	if maxChars <= 0 || len(msgs) == 0 {
		return msgs
	}
	budget := maxChars - reserved
	if budget < 512 {
		budget = 512
	}
	out := cloneMessages(msgs)
	// Pass 1: aggressively shrink tool results from oldest to newest until under budget.
	for i := 0; i < len(out) && estimateMessageChars(out) > budget; i++ {
		for j := range out[i].Parts {
			r := out[i].Parts[j].Result
			if r == nil || len(r.Content) <= 240 {
				continue
			}
			r.Content = truncateChars(r.Content, max(240, len(r.Content)/2))
		}
	}
	// Pass 2: drop the oldest message group while keeping the newest one.
	for len(out) > 1 && estimateMessageChars(out) > budget {
		next := 1
		for next < len(out) && out[next].Role == niro.RoleTool {
			next++
		}
		if next >= len(out) {
			// Dropping would remove everything (or strand the last tool result).
			break
		}
		out = out[next:]
	}
	// Pass 3: hard-cap the last tool payloads if still oversized.
	if estimateMessageChars(out) > budget {
		for i := range out {
			for j := range out[i].Parts {
				if r := out[i].Parts[j].Result; r != nil {
					r.Content = truncateChars(r.Content, 240)
				}
				if out[i].Parts[j].Text != "" && len(out[i].Parts[j].Text) > 800 {
					out[i].Parts[j].Text = truncateChars(out[i].Parts[j].Text, 800)
				}
			}
		}
	}
	return out
}

func cloneMessages(msgs []niro.Message) []niro.Message {
	out := make([]niro.Message, len(msgs))
	for i, m := range msgs {
		parts := make([]niro.Part, len(m.Parts))
		copy(parts, m.Parts)
		for j := range parts {
			if parts[j].Tool != nil {
				c := *parts[j].Tool
				parts[j].Tool = &c
			}
			if parts[j].Result != nil {
				c := *parts[j].Result
				parts[j].Result = &c
			}
		}
		out[i] = niro.Message{Role: m.Role, Parts: parts}
	}
	return out
}

// StreamWithToolHandling wraps a Provider and executes tool calls automatically.
type StreamWithToolHandling struct {
	provider niro.Provider
	loop     *ToolLoop
}

// NewStreamWithToolHandling creates a provider that automatically executes tools.
func NewStreamWithToolHandling(p niro.Provider, executor ToolExecutor, maxRounds int) *StreamWithToolHandling {
	return &StreamWithToolHandling{
		provider: p,
		loop:     NewToolLoop(executor, maxRounds),
	}
}

// NewStreamWithToolHandlingOptions creates a provider wrapper with full options.
func NewStreamWithToolHandlingOptions(p niro.Provider, executor ToolExecutor, opts ToolStreamOptions) *StreamWithToolHandling {
	return &StreamWithToolHandling{
		provider: p,
		loop:     NewToolLoopWithOptions(executor, opts),
	}
}

// Generate implements niro.Provider and preserves streaming while handling tools.
func (swth *StreamWithToolHandling) Generate(ctx context.Context, req *niro.Request) (*niro.Stream, error) {
	return swth.loop.GenerateWithTools(ctx, swth.provider, req)
}
