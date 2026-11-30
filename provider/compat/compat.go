// Package compat implements a Niro Provider using raw HTTP + SSE.
// No external SDK dependencies — stdlib only.
//
// Use this for:
//   - OpenAI-compatible endpoints (Ollama, vLLM, LiteLLM, etc.)
//   - Environments where you can't install provider SDKs
//   - Lightweight single-binary deployments
//
// For production use with official APIs, prefer the SDK-backed providers
// (provider/openai, provider/anthropic, etc.) which handle auth,
// retries, and API quirks correctly.
//
// Usage:
//
//	llm := compat.New("https://api.openai.com/v1", os.Getenv("OPENAI_API_KEY"))
//	stream, err := llm.Generate(ctx, &niro.Request{
//	    Model: "gpt-4o",
//	    Messages: []niro.Message{niro.UserText("Hello")},
//	})
//
// Decide uses [niro.DecideViaChat] (JSON chat) — suitable for Ollama.
//
// # Thinking / reasoning
//
// When [niro.Options.ThinkingBudget] is set, requests send reasoning_effort:
// 0 → none, ≤1024 → low, ≤8192 → medium, otherwise high.
// That disables hidden “thinking” on Ollama-compat CAPABILITY models so max_tokens
// is spent on visible content and tool calls instead of empty finish=length replies.
//
// When [niro.Options.ContextWindow] > 0, requests set options.num_ctx (Ollama) so the
// host uses the model's real window instead of a small server default (often 4096).
//
// # Tool streams
//
// Tool-call deltas are flushed on any terminal finish_reason (not only tool_calls),
// and request ToolChoice is forwarded so callers can force text after tool rounds.
package compat

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/alexedtionweb/niro-stream"
	"github.com/alexedtionweb/niro-stream/internal/sse"
	"github.com/alexedtionweb/niro-stream/transport"
)

const (
	// maxErrorBodyBytes caps how much of a non-2xx response body we read into
	// the returned error message. A misbehaving (or hostile) gateway can stream
	// gigabytes; we only want enough context to debug the failure.
	maxErrorBodyBytes = 64 << 10 // 64 KiB

	// maxToolCallsPerChunk bounds the per-chunk tool-call index we trust from
	// the upstream stream. OpenAI tops out at ~256 parallel tool calls; using a
	// generous cap protects us from a malformed response that claims an
	// astronomical Index value and would otherwise allocate gigabytes.
	maxToolCallsPerChunk = 1024
)

// Provider implements niro.Provider using raw HTTP + SSE.
// Compatible with any OpenAI-style chat completions API.
type Provider struct {
	baseURL string
	apiKey  string
	client  *http.Client
	model   string
	headers map[string]string
}

var (
	_ niro.Provider         = (*Provider)(nil)
	_ niro.DecisionProvider = (*Provider)(nil)
)

// Option configures a Provider.
type Option func(*Provider)

// WithClient sets a custom HTTP client.
func WithClient(c *http.Client) Option {
	return func(p *Provider) { p.client = c }
}

// WithModel sets the default model.
func WithModel(model string) Option {
	return func(p *Provider) { p.model = model }
}

// WithHeader adds a custom HTTP header to all requests.
func WithHeader(key, value string) Option {
	return func(p *Provider) { p.headers[key] = value }
}

// New creates a compat provider.
//
// baseURL should be the API root (e.g. "https://api.openai.com/v1").
// apiKey can be empty for unauthenticated endpoints.
//
// The default HTTP client uses niro.DefaultHTTPClient which is optimized
// for high-concurrency streaming with keep-alive connection pooling.
// Override with WithClient if you need a custom transport.
func New(baseURL, apiKey string, opts ...Option) *Provider {
	p := &Provider{
		baseURL: strings.TrimRight(baseURL, "/"),
		apiKey:  apiKey,
		client:  transport.DefaultHTTPClient,
		model:   "gpt-4o",
		headers: make(map[string]string),
	}
	for _, o := range opts {
		o(p)
	}
	return p
}

// Generate implements niro.Provider.
func (p *Provider) Generate(ctx context.Context, req *niro.Request) (*niro.Stream, error) {
	if req == nil {
		return nil, niro.NewError(niro.ErrCodeInvalidRequest, "nil request")
	}
	if req.Options.ExperimentalReasoning {
		return nil, niro.NewError(niro.ErrCodeInvalidRequest, "experimental reasoning is not supported")
	}

	model := req.Model
	if model == "" {
		model = p.model
	}

	body, err := niro.JSONMarshal(buildRequest(model, req))
	if err != nil {
		return nil, niro.WrapError(niro.ErrCodeInvalidRequest, "marshal", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, "POST",
		p.baseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return nil, niro.WrapError(niro.ErrCodeInvalidRequest, "request", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")
	if p.apiKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+p.apiKey)
	}
	for k, v := range p.headers {
		httpReq.Header.Set(k, v)
	}

	resp, err := p.client.Do(httpReq)
	if err != nil {
		return nil, niro.WrapError(niro.ErrCodeProviderError, "do", err)
	}
	if resp.StatusCode != http.StatusOK {
		defer resp.Body.Close()
		b, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodyBytes))
		return nil, niro.NewErrorf(niro.ConvertHTTPStatusToCode(resp.StatusCode), "status %d: %s", resp.StatusCode, string(b))
	}

	stream, emitter := niro.NewStream(niro.DefaultStreamBuffer)
	go consume(ctx, resp.Body, emitter)
	return stream, nil
}

func consume(ctx context.Context, body io.ReadCloser, out *niro.Emitter) {
	defer out.Close()
	defer body.Close()

	reader := sse.NewReader(body)
	var tools []toolAccum

	for {
		ev, err := reader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			out.Error(niro.WrapError(niro.ErrCodeStreamError, "sse", err))
			return
		}

		var c chunk
		if err := niro.JSONUnmarshal(ev.Data, &c); err != nil {
			out.Error(niro.WrapError(niro.ErrCodeStreamError, "decode", err))
			return
		}

		if len(c.Choices) == 0 {
			// May contain usage data only
			if c.Usage != nil {
				usage := &niro.Usage{
					InputTokens:  c.Usage.PromptTokens,
					OutputTokens: c.Usage.CompletionTokens,
					TotalTokens:  c.Usage.TotalTokens,
				}
				_ = out.Emit(ctx, niro.UsageFrame(usage))
			}
			continue
		}

		choice := c.Choices[0]

		if choice.Delta.Content != "" {
			if err := out.Emit(ctx, niro.TextFrame(choice.Delta.Content)); err != nil {
				return
			}
		}

		for _, tc := range choice.Delta.ToolCalls {
			// Defend against malformed or hostile upstream responses that
			// claim an enormous Index — without this guard, the for-loop
			// below allocates ~Index*sizeof(toolAccum) bytes.
			if tc.Index < 0 || tc.Index >= maxToolCallsPerChunk {
				out.Error(niro.NewErrorf(niro.ErrCodeStreamError,
					"tool_call index %d out of range [0,%d)", tc.Index, maxToolCallsPerChunk))
				return
			}
			for tc.Index >= len(tools) {
				tools = append(tools, toolAccum{})
			}
			if tc.ID != "" {
				tools[tc.Index].ID = tc.ID
			}
			if tc.Function.Name != "" {
				tools[tc.Index].Name = tc.Function.Name
			}
			tools[tc.Index].Args.WriteString(tc.Function.Arguments)
		}

		// Flush pending tool calls on any terminal finish reason. Some OpenAI-
		// compatible servers (notably Ollama) hit max_tokens mid tool-call and
		// report finish_reason=length instead of tool_calls — dropping those
		// calls left callers with empty text and no KindToolCall frames.
		if choice.FinishReason != nil && len(tools) > 0 {
			for i := range tools {
				if tools[i].Name == "" && tools[i].ID == "" && tools[i].Args.Len() == 0 {
					continue
				}
				frame := niro.ToolCallFrame(&niro.ToolCall{
					ID:   tools[i].ID,
					Name: tools[i].Name,
					Args: json.RawMessage(tools[i].Args.String()),
				})
				if err := out.Emit(ctx, frame); err != nil {
					return
				}
			}
			tools = tools[:0]
		}

		// Usage may coexist with choices in the same chunk
		if c.Usage != nil {
			usage := &niro.Usage{
				InputTokens:  c.Usage.PromptTokens,
				OutputTokens: c.Usage.CompletionTokens,
				TotalTokens:  c.Usage.TotalTokens,
			}
			_ = out.Emit(ctx, niro.UsageFrame(usage))
		}
		// Set response meta from final chunk
		if choice.FinishReason != nil {
			meta := &niro.ResponseMeta{
				ID:           c.ID,
				Model:        c.Model,
				FinishReason: *choice.FinishReason,
			}
			out.SetResponse(meta)
		}
	}
}

// --- Request building ---

func buildRequest(model string, req *niro.Request) chatRequest {
	cr := chatRequest{
		Model:         model,
		Stream:        true,
		StreamOptions: &streamOptions{IncludeUsage: true},
		MaxTokens:     req.Options.MaxTokens,
		Temperature:   req.Options.Temperature,
		TopP:          req.Options.TopP,
		Stop:          req.Options.Stop,
	}

	// Ollama OpenAI-compat: reasoning_effort=none disables CAPABILITY thinking.
	// Without this, thinking models burn max_tokens on hidden reasoning and often
	// return empty content (finish=length) with no KindText frames.
	if req.Options.ThinkingBudget != nil {
		cr.ReasoningEffort = reasoningEffort(*req.Options.ThinkingBudget)
	}
	// Ollama (and some OpenAI-compat hosts) default to a small context (often 4k)
	// unless options.num_ctx is set — map ContextWindow so 128k models can be used.
	if req.Options.ContextWindow > 0 {
		cr.Options = map[string]any{"num_ctx": req.Options.ContextWindow}
	}

	msgs := req.EffectiveMessages()
	for _, msg := range msgs {
		cr.Messages = append(cr.Messages, convertMessage(msg))
	}

	for _, tool := range req.Tools {
		ct := chatTool{Type: "function"}
		ct.Function.Name = tool.Name
		ct.Function.Description = tool.Description
		ct.Function.Parameters = tool.Parameters
		cr.Tools = append(cr.Tools, ct)
	}

	switch req.ToolChoice {
	case "":
		// omit
	case niro.ToolChoiceAuto, niro.ToolChoiceNone, niro.ToolChoiceRequired:
		cr.ToolChoice = string(req.ToolChoice)
	default:
		if name := strings.TrimPrefix(string(req.ToolChoice), niro.ToolChoiceFuncPrefix); name != "" && name != string(req.ToolChoice) {
			cr.ToolChoice = map[string]any{
				"type":     "function",
				"function": map[string]string{"name": name},
			}
		} else {
			cr.ToolChoice = string(req.ToolChoice)
		}
	}

	switch req.ResponseFormat {
	case "json":
		cr.ResponseFormat = &chatResponseFormat{Type: "json_object"}
	case "json_schema":
		name, schema := splitJSONSchema(req.ResponseSchema)
		cr.ResponseFormat = &chatResponseFormat{
			Type: "json_schema",
			JSONSchema: &chatJSONSchema{
				Name:   name,
				Schema: schema,
				Strict: true,
			},
		}
	}

	return cr
}

func splitJSONSchema(raw json.RawMessage) (string, json.RawMessage) {
	if len(raw) == 0 {
		return "response", raw
	}
	var wrap struct {
		Name   string          `json:"name"`
		Schema json.RawMessage `json:"schema"`
	}
	if err := niro.JSONUnmarshal(raw, &wrap); err == nil && len(wrap.Schema) > 0 {
		name := wrap.Name
		if name == "" {
			name = "response"
		}
		return name, wrap.Schema
	}
	return "response", raw
}

func convertMessage(msg niro.Message) chatMessage {
	cm := chatMessage{Role: string(msg.Role)}

	if msg.Role == niro.RoleTool && len(msg.Parts) > 0 && msg.Parts[0].Result != nil {
		r := msg.Parts[0].Result
		cm.ToolCallID = r.CallID
		cm.Content = ensureNonEmptyText(r.Content)
		return cm
	}

	if len(msg.Parts) == 1 && msg.Parts[0].Kind == niro.KindText {
		cm.Content = ensureNonEmptyText(msg.Parts[0].Text)
		return cm
	}

	var parts []chatContent
	for _, p := range msg.Parts {
		switch p.Kind {
		case niro.KindText:
			parts = append(parts, chatContent{Type: "text", Text: ensureNonEmptyText(p.Text)})
		case niro.KindImage:
			url := p.URL
			if url == "" && len(p.Data) > 0 {
				url = "data:" + p.Mime + ";base64," + base64.StdEncoding.EncodeToString(p.Data)
			}
			parts = append(parts, chatContent{
				Type:     "image_url",
				ImageURL: &chatImageURL{URL: url},
			})
		case niro.KindAudio:
			format := audioFormat(p.Mime)
			parts = append(parts, chatContent{
				Type: "input_audio",
				InputAudio: &chatAudio{
					Data:   base64.StdEncoding.EncodeToString(p.Data),
					Format: format,
				},
			})
		}
	}
	cm.Content = parts

	if msg.Role == niro.RoleAssistant {
		for _, p := range msg.Parts {
			if p.Kind == niro.KindToolCall && p.Tool != nil {
				tc := chatToolCall{ID: p.Tool.ID, Type: "function"}
				tc.Function.Name = p.Tool.Name
				tc.Function.Arguments = string(p.Tool.Args)
				cm.ToolCalls = append(cm.ToolCalls, tc)
			}
		}
	}

	return cm
}

// ensureNonEmptyText returns s, or " " if s is empty, for API compatibility (e.g. handoff with no classifier text).
func ensureNonEmptyText(s string) string {
	if s == "" {
		return " "
	}
	return s
}

func audioFormat(mime string) string {
	switch {
	case strings.Contains(mime, "mp3"):
		return "mp3"
	case strings.Contains(mime, "opus"):
		return "opus"
	case strings.Contains(mime, "flac"):
		return "flac"
	default:
		return "wav"
	}
}

// --- JSON types ---

type chatRequest struct {
	Model           string              `json:"model"`
	Messages        []chatMessage       `json:"messages"`
	Stream          bool                `json:"stream"`
	StreamOptions   *streamOptions      `json:"stream_options,omitempty"`
	Tools           []chatTool          `json:"tools,omitempty"`
	MaxTokens       int                 `json:"max_tokens,omitempty"`
	Temperature     *float64            `json:"temperature,omitempty"`
	TopP            *float64            `json:"top_p,omitempty"`
	Stop            []string            `json:"stop,omitempty"`
	ToolChoice      any                 `json:"tool_choice,omitempty"`
	ReasoningEffort string              `json:"reasoning_effort,omitempty"`
	ResponseFormat  *chatResponseFormat `json:"response_format,omitempty"`
	Options         map[string]any      `json:"options,omitempty"` // Ollama: num_ctx, etc.
}

type chatResponseFormat struct {
	Type       string          `json:"type"`
	JSONSchema *chatJSONSchema `json:"json_schema,omitempty"`
}

type chatJSONSchema struct {
	Name   string          `json:"name"`
	Schema json.RawMessage `json:"schema"`
	Strict bool            `json:"strict,omitempty"`
}

type streamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

type chatMessage struct {
	Role       string         `json:"role"`
	Content    any            `json:"content"`
	ToolCalls  []chatToolCall `json:"tool_calls,omitempty"`
	ToolCallID string         `json:"tool_call_id,omitempty"`
}

type chatContent struct {
	Type       string        `json:"type"`
	Text       string        `json:"text,omitempty"`
	ImageURL   *chatImageURL `json:"image_url,omitempty"`
	InputAudio *chatAudio    `json:"input_audio,omitempty"`
}

type chatImageURL struct {
	URL string `json:"url"`
}

type chatAudio struct {
	Data   string `json:"data"`
	Format string `json:"format"`
}

type chatToolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type chatTool struct {
	Type     string `json:"type"`
	Function struct {
		Name        string          `json:"name"`
		Description string          `json:"description"`
		Parameters  json.RawMessage `json:"parameters"`
	} `json:"function"`
}

type chunk struct {
	ID      string        `json:"id"`
	Model   string        `json:"model"`
	Choices []chunkChoice `json:"choices"`
	Usage   *chunkUsage   `json:"usage,omitempty"`
}

type chunkChoice struct {
	Delta struct {
		Content   string      `json:"content"`
		ToolCalls []toolDelta `json:"tool_calls"`
	} `json:"delta"`
	FinishReason *string `json:"finish_reason"`
}

type chunkUsage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

type toolDelta struct {
	Index    int    `json:"index"`
	ID       string `json:"id"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type toolAccum struct {
	ID   string
	Name string
	Args strings.Builder
}

func reasoningEffort(budget int) string {
	switch {
	case budget <= 0:
		return "none"
	case budget <= 1024:
		return "low"
	case budget <= 8192:
		return "medium"
	default:
		return "high"
	}
}
