// Package openai implements model.Model for any OpenAI-compatible chat API: OpenAI, Ollama, vLLM, OpenRouter,
// Qwen Cloud. Streaming assembles tool calls from deltas; 429, 5xx and network failures map to
// model.ErrUnavailable.
package openai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"unicode/utf8"

	oai "github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"
	"github.com/openai/openai-go/v3/packages/respjson"
	"github.com/openai/openai-go/v3/shared"

	"github.com/Long-Honey-Road/Go-loom/model"
)

type Config struct {
	BaseURL string
	Model   string
	APIKey  string
	// ReasoningEffort is sent as reasoning_effort when set; "none" turns thinking off.
	ReasoningEffort string
	// MaxRetries is the SDK retry budget for 429 and 5xx; zero means a single attempt.
	MaxRetries int
	// Temperature is sent when set; nil keeps the model default.
	Temperature *float64
}

type Client struct {
	api         oai.Client
	model       string
	effort      string
	temperature *float64
}

func New(cfg Config) *Client {
	return &Client{
		api: oai.NewClient(
			option.WithBaseURL(cfg.BaseURL),
			option.WithAPIKey(cfg.APIKey),
			option.WithMaxRetries(cfg.MaxRetries),
		),
		model:       cfg.Model,
		effort:      cfg.ReasoningEffort,
		temperature: cfg.Temperature,
	}
}

func (c *Client) Chat(ctx context.Context, req model.Request) (model.Response, error) {
	params, err := c.params(req)
	if err != nil {
		return model.Response{}, err
	}

	completion, err := c.api.Chat.Completions.New(ctx, params)
	if err != nil {
		return model.Response{}, classify(err)
	}
	if len(completion.Choices) == 0 {
		return model.Response{}, fmt.Errorf("%w: no choices", model.ErrBadResponse)
	}

	return response(completion.Choices[0], completion.Usage)
}

func response(choice oai.ChatCompletionChoice, usage oai.CompletionUsage) (model.Response, error) {
	reason := finishReason(choice.FinishReason)
	msg := choice.Message
	out := model.Message{Role: model.RoleAssistant, Content: msg.Content}
	for _, tc := range msg.ToolCalls {
		args := json.RawMessage(tc.Function.Arguments)
		if !json.Valid(args) {
			cutOff := ""
			if reason == model.FinishLength {
				cutOff = " (cut by the token limit)"
			}
			return model.Response{}, fmt.Errorf("%w: tool %q arguments are not JSON%s",
				model.ErrBadResponse, tc.Function.Name, cutOff)
		}
		out.ToolCalls = append(out.ToolCalls, model.ToolCall{ID: tc.ID, Name: tc.Function.Name, Arguments: args})
	}
	return model.Response{
		Message: out,
		Usage: model.Usage{
			PromptTokens:     int(usage.PromptTokens),
			CompletionTokens: int(usage.CompletionTokens),
		},
		FinishReason: reason,
	}, nil
}

// finishReason maps the API's finish_reason to loom's.
func finishReason(s string) model.FinishReason {
	switch s {
	case "content_filter":
		return model.FinishFiltered
	case "function_call": // the old name of tool_calls
		return model.FinishToolCalls
	}
	return model.FinishReason(s) // "stop", "length" and "tool_calls" match as they are
}

func (c *Client) params(req model.Request) (oai.ChatCompletionNewParams, error) {
	p := oai.ChatCompletionNewParams{Model: c.model}
	effort := c.effort
	if req.ReasoningEffort != "" {
		effort = req.ReasoningEffort
	}
	if effort != "" {
		p.ReasoningEffort = shared.ReasoningEffort(effort)
	}
	if c.temperature != nil {
		p.Temperature = oai.Float(*c.temperature)
	}

	for _, m := range req.Messages {
		msg, err := message(m)
		if err != nil {
			return p, err
		}
		p.Messages = append(p.Messages, msg)
	}

	for _, t := range req.Tools {
		var schema shared.FunctionParameters
		if err := json.Unmarshal(t.Parameters, &schema); err != nil {
			return p, fmt.Errorf("tool %q parameters: %w", t.Name, err)
		}
		p.Tools = append(p.Tools, oai.ChatCompletionFunctionTool(shared.FunctionDefinitionParam{
			Name:        t.Name,
			Description: oai.String(t.Description),
			Parameters:  schema,
		}))
	}

	if req.Format != nil {
		p.ResponseFormat = oai.ChatCompletionNewParamsResponseFormatUnion{
			OfJSONSchema: &shared.ResponseFormatJSONSchemaParam{
				JSONSchema: shared.ResponseFormatJSONSchemaJSONSchemaParam{
					Name:   req.Format.Name,
					Strict: oai.Bool(true),
					Schema: req.Format.Schema,
				},
			},
		}
	}
	return p, nil
}

func message(m model.Message) (oai.ChatCompletionMessageParamUnion, error) {
	switch m.Role {
	case model.RoleSystem:
		return oai.SystemMessage(m.Content), nil
	case model.RoleUser:
		return oai.UserMessage(m.Content), nil
	case model.RoleTool:
		return oai.ToolMessage(m.Content, m.ToolCallID), nil
	case model.RoleAssistant:
		a := oai.ChatCompletionAssistantMessageParam{}
		if m.Content != "" {
			a.Content.OfString = oai.String(m.Content)
		}
		for _, tc := range m.ToolCalls {
			a.ToolCalls = append(a.ToolCalls, oai.ChatCompletionMessageToolCallUnionParam{
				OfFunction: &oai.ChatCompletionMessageFunctionToolCallParam{
					ID: tc.ID,
					Function: oai.ChatCompletionMessageFunctionToolCallFunctionParam{
						Name:      tc.Name,
						Arguments: string(tc.Arguments),
					},
				},
			})
		}
		return oai.ChatCompletionMessageParamUnion{OfAssistant: &a}, nil
	default:
		return oai.ChatCompletionMessageParamUnion{}, fmt.Errorf("unknown message role %q", m.Role)
	}
}

// classify marks failures worth retrying or escalating as model.ErrUnavailable.
func classify(err error) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	if apiErr, ok := errors.AsType[*oai.Error](err); ok {
		return &model.APIError{
			Status:   apiErr.StatusCode,
			Message:  serverMassage(apiErr),
			Endpoint: endpoint(apiErr.Request),
			Err:      apiErr,
		}
	}
	return fmt.Errorf("%w: %w", model.ErrUnavailable, err)
}

func truncateUTF8(b []byte, maxBytes int) []byte {
	if len(b) <= maxBytes {
		return b
	}
	for maxBytes > 0 && !utf8.RuneStart(b[maxBytes]) {
		maxBytes--
	}
	return b[:maxBytes]
}

const maxMessage = 300

func serverMassage(e *oai.Error) string {
	switch {
	case e.Message != "":
		return cut(e.Message, maxMessage)
	case e.RawJSON() != "":
		return cut(e.RawJSON(), maxMessage)
	case e.Response != nil && e.Response.Body != nil:
		b, _ := io.ReadAll(io.LimitReader(e.Response.Body, utf8.UTFMax+maxMessage))
		if len(b) == 0 {
			return ""
		}
		b = truncateUTF8(b, maxMessage)
		return fmt.Sprintf("%s body %s", e.Response.Header.Get("Content-Type"), b)
	}
	return ""
}

func endpoint(r *http.Request) string {
	if r == nil || r.URL == nil {
		return ""
	}
	return r.Method + " " + r.URL.Path
}

func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

func readReasoning(fields map[string]respjson.Field) string {
	for _, key := range []string{"reasoning_content", "reasoning"} {
		field, ok := fields[key]
		if !ok {
			continue
		}

		var text string
		if err := json.Unmarshal([]byte(field.Raw()), &text); err == nil && text != "" {
			return text
		}
	}
	return ""
}

// Stream delivers answer and reasoning deltas through callbacks and returns assembled tool calls.
func (c *Client) Stream(ctx context.Context, req model.Request, callbacks model.StreamCallbacks) (model.Response, error) {
	params, err := c.params(req)
	if err != nil {
		return model.Response{}, err
	}
	params.StreamOptions = oai.ChatCompletionStreamOptionsParam{IncludeUsage: oai.Bool(true)}

	var httpResp *http.Response
	stream := c.api.Chat.Completions.NewStreaming(ctx, params, option.WithResponseInto(&httpResp))
	defer stream.Close()
	var acc oai.ChatCompletionAccumulator
	var finish string
	for stream.Next() {
		chunk := stream.Current()
		if acc.AddChunk(chunk) {
			for _, choice := range chunk.Choices {
				if choice.Index != 0 {
					continue
				}
				delta := choice.Delta
				// The SDK clears the finish reason even for an empty trailing choice.
				if choice.FinishReason != "" {
					finish = choice.FinishReason
				} else if finish != "" && (delta.Content != "" || delta.Refusal != "" ||
					len(delta.ToolCalls) != 0 || readReasoning(delta.JSON.ExtraFields) != "") {
					finish = ""
				}
			}
		}

		if len(chunk.Choices) == 0 {
			continue
		}
		delta := chunk.Choices[0].Delta

		if callbacks.OnReasoning != nil {
			if text := readReasoning(delta.JSON.ExtraFields); text != "" {
				callbacks.OnReasoning(text)
			}
		}

		if callbacks.OnAnswer != nil && delta.Content != "" {
			callbacks.OnAnswer(delta.Content)
		}

	}
	if err := stream.Err(); err != nil {
		return model.Response{}, classify(err)
	}
	if len(acc.Choices) == 0 {
		return model.Response{}, emptyStream(httpResp)
	}
	choice := acc.Choices[0]
	if finish == "" {
		return model.Response{}, fmt.Errorf("%w: stream ended without a finish reason", model.ErrBadResponse)
	}
	choice.FinishReason = finish
	return response(choice, acc.Usage)
}

// emptyStream explains why a successful HTTP response yielded no completion choices.
func emptyStream(r *http.Response) error {
	if r != nil {
		ct := r.Header.Get("Content-Type")
		if mediaType, _, err := mime.ParseMediaType(ct); err != nil || mediaType != "text/event-stream" {
			where := ""
			if ep := endpoint(r.Request); ep != "" {
				where = " from " + ep
			}
			return fmt.Errorf("%w: expected an event stream, got Content-Type %q%s; check BaseURL",
				model.ErrBadResponse, ct, where)
		}
	}
	return fmt.Errorf("%w: empty stream: no completion choices received", model.ErrBadResponse)
}

var _ model.Model = (*Client)(nil)
