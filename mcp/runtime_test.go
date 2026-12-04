package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/Long-Honey-Road/Go-loom/agent"
	"github.com/Long-Honey-Road/Go-loom/model"
	"github.com/Long-Honey-Road/Go-loom/model/fake"
	"github.com/Long-Honey-Road/Go-loom/tool"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

type approvalRuntime struct {
	calls chan user
}

func (r approvalRuntime) Definitions(context.Context) []tool.Definition {
	return []tool.Definition{{
		Name: "change", Title: "Change mode", Parameters: json.RawMessage(`{"type":"object"}`),
	}}
}

const approvalBody = `{"call_id":"test-call","status":"approval_required"}`

func (r approvalRuntime) Call(ctx context.Context, call tool.Invocation) (json.RawMessage, error) {
	if call.Name != "change" || string(call.Arguments) != "{}" {
		return nil, fmt.Errorf("unexpected invocation: %+v", call)
	}
	who, _ := tool.CallerFrom[user](ctx)
	r.calls <- who
	tool.Emit(ctx, "approval", "test-call")
	return nil, &tool.ResponseError{Code: "approval_required", JSON: json.RawMessage(approvalBody)}
}

func TestAgentAndMCPUseTheSameRuntime(t *testing.T) {
	runtime := approvalRuntime{calls: make(chan user, 2)}
	ctx := context.Background()
	mcpCaller := user{ID: "mcp"}
	mcpEvents := make(chan tool.Event, 1)
	client := connect(t, NewRuntimeServer(runtime, mcpCaller, Options{
		Name: "runtime-test", OnEvent: func(e tool.Event) { mcpEvents <- e },
	}))
	defs, err := client.ListTools(ctx, nil)
	if err != nil || len(defs.Tools) != 1 || defs.Tools[0].Name != "change" || defs.Tools[0].Title != "Change mode" {
		t.Fatalf("MCP definitions = %+v, err = %v", defs, err)
	}
	mcpResult, err := client.CallTool(ctx, &sdk.CallToolParams{Name: "change"})
	if err != nil || !mcpResult.IsError {
		t.Fatalf("MCP result = %+v, err = %v", mcpResult, err)
	}
	mcpBody, err := json.Marshal(mcpResult.StructuredContent)
	if err != nil || string(mcpBody) != approvalBody {
		t.Fatalf("MCP body = %s, err = %v", mcpBody, err)
	}
	if got := <-runtime.calls; got != mcpCaller {
		t.Fatalf("MCP caller = %+v, want %+v", got, mcpCaller)
	}
	select {
	case event := <-mcpEvents:
		if event.Tool != "change" || event.Type != "approval" {
			t.Fatalf("MCP event = %+v", event)
		}
	default:
		t.Fatal("MCP missed runtime event")
	}
	chatCaller := user{ID: "chat"}
	m := fake.New(
		fake.ToolCall("change", struct{}{}).Expect(func(req model.Request) error {
			if len(req.Tools) != 1 || req.Tools[0].Name != "change" {
				return fmt.Errorf("model definitions = %+v", req.Tools)
			}
			return nil
		}),
		fake.Text("confirmation required").Expect(func(req model.Request) error {
			msg := req.Messages[len(req.Messages)-1]
			if msg.Role != model.RoleTool || msg.Content != string(mcpBody) || msg.ToolCallID != "call_change" {
				return fmt.Errorf("model tool result = %+v", msg)
			}
			return nil
		}),
	)
	agentModel := agent.WrapModel(func(next agent.ModelFunc) agent.ModelFunc {
		return func(ctx context.Context, req model.Request, callbacks model.StreamCallbacks) (model.Response, error) {
			resp, err := next(ctx, req, callbacks)
			if err == nil && len(resp.Message.ToolCalls) != 0 {
				resp.Message.ToolCalls[0].Arguments = nil
			}
			return resp, err
		}
	})
	out, err := agent.New(m, agent.WithToolRuntime(runtime), agentModel).Run(ctx, agent.Turn{
		Messages: []model.Message{{Role: model.RoleUser, Content: "change"}},
		Caller:   chatCaller,
	})
	if err != nil || out.Text != "confirmation required" || out.Trace.Steps[0].Tools[0].Code != "approval_required" {
		t.Fatalf("chat result = %+v, err = %v", out, err)
	}
	if len(out.Events) != 1 || out.Events[0].Tool != "change" {
		t.Fatalf("chat events = %+v", out.Events)
	}
	if got := <-runtime.calls; got != chatCaller {
		t.Fatalf("chat caller = %+v, want %+v", got, chatCaller)
	}
}
