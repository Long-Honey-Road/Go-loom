package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/Long-Honey-Road/Go-loom/model"
	"github.com/Long-Honey-Road/Go-loom/model/fake"
	"github.com/Long-Honey-Road/Go-loom/tool"
)

type testToolRuntime struct {
	list func(context.Context) []tool.Definition
	call func(context.Context, tool.Invocation) (json.RawMessage, error)
}

func (r testToolRuntime) Definitions(ctx context.Context) []tool.Definition {
	return r.list(ctx)
}

func (r testToolRuntime) Call(ctx context.Context, call tool.Invocation) (json.RawMessage, error) {
	return r.call(ctx, call)
}

func TestRunUsesApplicationToolRuntime(t *testing.T) {
	checkCaller := func(ctx context.Context) {
		t.Helper()
		caller, ok := tool.CallerFrom[user](ctx)
		if !ok || caller.ID != "owner" {
			t.Errorf("caller = %+v, present = %t", caller, ok)
		}
	}
	calls := 0
	runtime := testToolRuntime{
		list: func(ctx context.Context) []tool.Definition {
			checkCaller(ctx)
			return []tool.Definition{{Name: "check", Parameters: json.RawMessage(`{"type":"object"}`)}}
		},
		call: func(ctx context.Context, call tool.Invocation) (json.RawMessage, error) {
			checkCaller(ctx)
			calls++
			if call.Name != "check" || string(call.Arguments) != "{}" {
				return nil, fmt.Errorf("unexpected call: %+v", call)
			}
			return json.RawMessage(`{"ready":true}`), nil
		},
	}
	m := fake.New(
		fake.ToolCall("check", struct{}{}).Expect(func(req model.Request) error {
			if len(req.Tools) != 1 || req.Tools[0].Name != "check" {
				return fmt.Errorf("offered tools = %+v", req.Tools)
			}
			return nil
		}),
		fake.Text("ready").Expect(func(req model.Request) error {
			last := req.Messages[len(req.Messages)-1]
			if last.Role != model.RoleTool || last.ToolCallID != "call_check" || last.Content != `{"ready":true}` {
				return fmt.Errorf("tool result = %+v", last)
			}
			return nil
		}),
	)
	turn := ask("check status")
	turn.Caller = user{ID: "owner"}
	res, err := New(m, WithToolRuntime(runtime)).Run(context.Background(), turn)
	if err != nil || res.Text != "ready" || calls != 1 {
		t.Fatalf("text = %q, calls = %d, err = %v", res.Text, calls, err)
	}
}
