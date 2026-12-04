package openai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Long-Honey-Road/Go-loom/agent"
	"github.com/Long-Honey-Road/Go-loom/model"
)

// streamServer answers with the given SSE chunks, one data line each, then [DONE].
func streamServer(t *testing.T, chunks []string) (*httptest.Server, *map[string]any) {
	t.Helper()
	var body map[string]any
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		w.Header().Set("Content-Type", "text/event-stream")
		for _, c := range chunks {
			fmt.Fprintf(w, "data: %s\n\n", c)
			w.(http.Flusher).Flush()
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(s.Close)
	return s, &body
}

func chunk(delta, finish string) string {
	f := "null"
	if finish != "" {
		f = `"` + finish + `"`
	}
	return `{"id":"c","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":` + delta + `,"finish_reason":` + f + `}]}`
}

const usageChunk = `{"id":"c","object":"chat.completion.chunk","created":1,"model":"m","choices":[],"usage":{"prompt_tokens":19,"completion_tokens":4,"total_tokens":23}}`

func ask() model.Request {
	return model.Request{Messages: []model.Message{{Role: model.RoleUser, Content: "hi"}}}
}

func TestStreamEmitsTextDeltas(t *testing.T) {
	s, body := streamServer(t, []string{
		chunk(`{"role":"assistant","content":"Па"}`, ""),
		chunk(`{"content":"риж"}`, ""),
		chunk(`{}`, "stop"),
		usageChunk,
	})
	c := New(Config{BaseURL: s.URL, Model: "m"})
	var deltas []string

	resp, err := c.Stream(context.Background(), ask(), model.StreamCallbacks{OnAnswer: func(d string) { deltas = append(deltas, d) }})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}

	if !slices.Equal(deltas, []string{"Па", "риж"}) {
		t.Errorf("deltas = %q", deltas)
	}
	if resp.Message.Role != model.RoleAssistant || resp.Message.Content != "Париж" || len(resp.Message.ToolCalls) != 0 {
		t.Errorf("message = %+v", resp.Message)
	}
	if resp.Usage != (model.Usage{PromptTokens: 19, CompletionTokens: 4}) {
		t.Errorf("usage = %+v", resp.Usage)
	}
	opts, _ := (*body)["stream_options"].(map[string]any)
	if (*body)["stream"] != true || opts["include_usage"] != true {
		t.Errorf("request stream=%v stream_options=%v", (*body)["stream"], (*body)["stream_options"])
	}
}

func TestStreamAssemblesToolCalls(t *testing.T) {
	s, _ := streamServer(t, []string{
		chunk(`{"role":"assistant","tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"search_docs","arguments":"{\"query\":"}}]}`, ""),
		chunk(`{"tool_calls":[{"index":0,"function":{"arguments":"\"dev\"}"}}]}`, ""),
		chunk(`{}`, "tool_calls"),
	})
	c := New(Config{BaseURL: s.URL, Model: "m"})
	deltas := 0

	resp, err := c.Stream(context.Background(), ask(), model.StreamCallbacks{OnAnswer: func(string) { deltas++ }})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}

	if deltas != 0 {
		t.Errorf("%d text deltas for a pure tool call", deltas)
	}
	calls := resp.Message.ToolCalls
	if len(calls) != 1 || calls[0].ID != "call_1" || calls[0].Name != "search_docs" || string(calls[0].Arguments) != `{"query":"dev"}` {
		t.Fatalf("tool calls = %+v", calls)
	}
}

func TestStreamRejectsBrokenToolArguments(t *testing.T) {
	s, _ := streamServer(t, []string{
		chunk(`{"role":"assistant","tool_calls":[{"index":0,"id":"c","type":"function","function":{"name":"x","arguments":"{oops"}}]}`, ""),
		chunk(`{}`, "tool_calls"),
	})
	_, err := New(Config{BaseURL: s.URL, Model: "m"}).Stream(context.Background(), ask(), model.StreamCallbacks{})
	if !errors.Is(err, model.ErrBadResponse) {
		t.Fatalf("error = %v, want ErrBadResponse", err)
	}
}

func TestStreamKeepsFinishReasonBeforeTrailingChoice(t *testing.T) {
	s, _ := streamServer(t, []string{
		chunk(`{"role":"assistant","tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"check","arguments":"{}"}}]}`, ""),
		chunk(`{}`, "tool_calls"),
		chunk(`{}`, ""),
		usageChunk,
	})
	resp, err := New(Config{BaseURL: s.URL, Model: "m"}).Stream(context.Background(), ask(), model.StreamCallbacks{})
	if err != nil || resp.FinishReason != model.FinishToolCalls || len(resp.Message.ToolCalls) != 1 {
		t.Fatalf("response = %+v, error = %v; want one completed tool call", resp, err)
	}
}

func TestStreamRequiresFinishReasonAfterMoreToolArguments(t *testing.T) {
	s, _ := streamServer(t, []string{
		chunk(`{"role":"assistant","tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"check","arguments":"{"}}]}`, ""),
		chunk(`{}`, "tool_calls"),
		chunk(`{"tool_calls":[{"index":0,"function":{"arguments":"}"}}]}`, ""),
	})
	resp, err := New(Config{BaseURL: s.URL, Model: "m"}).Stream(context.Background(), ask(), model.StreamCallbacks{})
	if !errors.Is(err, model.ErrBadResponse) || len(resp.Message.ToolCalls) != 0 {
		t.Fatalf("calls = %+v, error = %v; want ErrBadResponse and no calls", resp.Message.ToolCalls, err)
	}
}

func TestStreamRejectsToolCallsWithoutFinishReason(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		delta := `{"role":"assistant","tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"check","arguments":"{}"}}]}`
		fmt.Fprintf(w, "data: %s\n\n", chunk(delta, ""))
	}))
	defer s.Close()

	resp, err := New(Config{BaseURL: s.URL, Model: "m"}).Stream(context.Background(), ask(), model.StreamCallbacks{})
	if !errors.Is(err, model.ErrBadResponse) || len(resp.Message.ToolCalls) != 0 {
		t.Fatalf("calls = %+v, error = %v; want ErrBadResponse and no calls", resp.Message.ToolCalls, err)
	}
}

func TestStreamRejectsEmptyStream(t *testing.T) {
	s, _ := streamServer(t, nil)
	_, err := New(Config{BaseURL: s.URL, Model: "m"}).Stream(context.Background(), ask(), model.StreamCallbacks{})
	if !errors.Is(err, model.ErrBadResponse) {
		t.Fatalf("error = %v, want ErrBadResponse", err)
	}
}

func TestStreamMapsProviderFailure(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = io.WriteString(w, `{"error":{"message":"busy"}}`)
	}))
	t.Cleanup(s.Close)

	_, err := New(Config{BaseURL: s.URL, Model: "m"}).Stream(context.Background(), ask(), model.StreamCallbacks{})
	if !errors.Is(err, model.ErrUnavailable) {
		t.Fatalf("error = %v, want ErrUnavailable", err)
	}
}

func TestStreamTimesOutMidStream(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: %s\n\n", chunk(`{"role":"assistant","content":"Па"}`, ""))
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
	}))
	t.Cleanup(s.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	_, err := New(Config{BaseURL: s.URL, Model: "m"}).Stream(ctx, ask(), model.StreamCallbacks{})
	if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, model.ErrUnavailable) {
		t.Fatalf("error = %v, want DeadlineExceeded, not ErrUnavailable", err)
	}
}

func TestStreamRejectsInvalidRequest(t *testing.T) {
	_, err := New(Config{BaseURL: "http://127.0.0.1:1", Model: "m"}).Stream(context.Background(),
		model.Request{Messages: []model.Message{{Role: "narrator"}}}, model.StreamCallbacks{})
	if err == nil || !strings.Contains(err.Error(), "role") {
		t.Fatalf("error = %v, want unknown role", err)
	}
}

func TestStreamPreservesLengthFinishReason(t *testing.T) {
	s, _ := streamServer(t, []string{
		chunk(`{"content":"partial answer"}`, ""),
		chunk(`{}`, "length"),
		usageChunk,
	})
	resp, err := New(Config{BaseURL: s.URL, Model: "m"}).Stream(context.Background(), ask(), model.StreamCallbacks{})
	if err != nil || resp.FinishReason != model.FinishLength || resp.Message.Content != "partial answer" {
		t.Fatalf("response = %+v, error = %v, want partial answer with FinishLength", resp, err)
	}
}

func TestEmptyStreamContentType(t *testing.T) {
	for _, tc := range []struct{ contentType, want string }{
		{"text/html; charset=utf-8", "check BaseURL"},
		{"Text/Event-Stream; charset=utf-8", "no completion choices"},
		{"text/event-stream-invalid", "check BaseURL"},
	} {
		t.Run(tc.contentType, func(t *testing.T) {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", tc.contentType)
				fmt.Fprint(w, "<html>proxy login</html>")
			}))
			t.Cleanup(s.Close)
			_, err := New(Config{BaseURL: s.URL, Model: "m"}).Stream(context.Background(), ask(), model.StreamCallbacks{})
			if !errors.Is(err, model.ErrBadResponse) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want ErrBadResponse with %q", err, tc.want)
			}
		})
	}
}

func TestAgentStreamsReasoningSeparatelyFromAnswer(t *testing.T) {
	s, _ := streamServer(t, []string{
		chunk(`{"role":"assistant","reasoning_content":"Считаю\n","reasoning":"ignored"}`, ""),
		chunk(`{"reasoning_content":{"unexpected":true},"reasoning":"6 × 7","content":"4"}`, ""),
		chunk(`{"reasoning_content":" "}`, ""),
		chunk(`{"reasoning_content":null,"content":"2"}`, ""),
		chunk(`{}`, "stop"),
		usageChunk,
	})
	m := New(Config{BaseURL: s.URL, Model: "m"})
	var answer, reasoning []string
	res, err := agent.New(m).Run(context.Background(), agent.Turn{
		Messages: ask().Messages,
		Stream: agent.Stream{
			OnAnswer:    func(d string) { answer = append(answer, d) },
			OnReasoning: func(d string) { reasoning = append(reasoning, d) },
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(reasoning, []string{"Считаю\n", "6 × 7", " "}) {
		t.Errorf("reasoning deltas = %q", reasoning)
	}
	if !slices.Equal(answer, []string{"4", "2"}) {
		t.Errorf("answer deltas = %q", answer)
	}
	if res.Text != "42" || len(res.Messages) != 1 || res.Messages[0].Content != "42" {
		t.Errorf("text = %q, messages = %+v, want only the answer", res.Text, res.Messages)
	}
	if len(res.Trace.Steps) != 1 || res.Trace.Steps[0].Text != "42" {
		t.Errorf("trace steps = %+v, want only the answer", res.Trace.Steps)
	}
}

func TestStreamRejectsTextWithoutFinishReason(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: %s\n\n", chunk(`{"role":"assistant","content":"unfinished"}`, ""))
		w.(http.Flusher).Flush()
	}))
	defer s.Close()

	var streamed string
	resp, err := New(Config{BaseURL: s.URL, Model: "m"}).Stream(context.Background(), ask(),
		model.StreamCallbacks{OnAnswer: func(delta string) { streamed += delta }})
	if streamed != "unfinished" || !errors.Is(err, model.ErrBadResponse) || resp.Message.Content != "" {
		t.Fatalf("streamed = %q, response = %+v, error = %v", streamed, resp, err)
	}
}
