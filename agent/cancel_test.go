package agent

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/Long-Honey-Road/Go-loom/model"
	"github.com/Long-Honey-Road/Go-loom/model/fake"
	"github.com/Long-Honey-Road/Go-loom/tool"
)

func TestRunStopsToolBatchAfterCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var ran []string
	first := tool.MustDefine("first", "First test tool", func(context.Context, struct{}) (bool, error) {
		ran = append(ran, "first")
		cancel()
		return true, nil
	})
	second := tool.MustDefine("second", "Second test tool", func(context.Context, struct{}) (bool, error) {
		ran = append(ran, "second")
		return true, nil
	})
	m := fake.New(fake.ToolCall("first", struct{}{}))
	batch := func(next ModelFunc) ModelFunc {
		return func(ctx context.Context, req model.Request, cb model.StreamCallbacks) (model.Response, error) {
			resp, err := next(ctx, req, cb)
			resp.Message.ToolCalls = append(resp.Message.ToolCalls, model.ToolCall{
				ID: "call_second", Name: "second", Arguments: []byte("{}"),
			})
			return resp, err
		}
	}

	var streamed recorder
	turn := ask("run both tools")
	turn.Stream = streamed.stream()
	res, err := New(m, Tools(tool.MustSet(first, second)), WrapModel(batch)).Run(ctx, turn)
	if !errors.Is(err, context.Canceled) || !slices.Equal(ran, []string{"first"}) {
		t.Fatalf("handlers = %v, error = %v; want only first and context.Canceled", ran, err)
	}
	if !slices.Equal(streamed.calls, []string{"first"}) {
		t.Fatalf("announced calls = %v; want only first", streamed.calls)
	}
	if len(res.Trace.Steps) != 1 || len(res.Trace.Steps[0].Tools) != 1 || res.Trace.Steps[0].Tools[0].Code != "ok" {
		t.Fatalf("trace = %+v; want one completed tool call", res.Trace.Steps)
	}
}
