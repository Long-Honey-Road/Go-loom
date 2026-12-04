// Package mcp serves a tool.Runtime over the Model Context Protocol, so any MCP client (Claude Code, MCP Inspector,
// another agent) gets the same tools with the same policy as the agent. Run the returned server on any transport
// of the official SDK: stdio, streamable HTTP.
package mcp

import (
	"context"
	"encoding/json"
	"errors"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Long-Honey-Road/Go-loom/tool"
)

// Options describe the server to clients.
type Options struct {
	Name         string
	Title        string
	Version      string
	Instructions string
	// OnEvent receives events the tools emit during calls; nil drops them.
	OnEvent func(tool.Event)
}

// NewServer lists the tools the policy allows to caller and runs calls through Set.Call with the same checks.
// A call of a tool that is not listed also reaches the set, so the client gets the set's refusal
// ({"error": "forbidden"}) rather than the SDK's "unknown tool". Errors come as {"error", "message"} with isError.
func NewServer(set tool.Set, policy tool.Policy, caller any, o Options) *sdk.Server {
	return NewRuntimeServer(set.Runtime(policy), caller, o)
}

// NewRuntimeServer takes a snapshot of definitions for caller and forwards every tool call to runtime.
func NewRuntimeServer(runtime tool.Runtime, caller any, o Options) *sdk.Server {
	srv := sdk.NewServer(&sdk.Implementation{Name: o.Name, Title: o.Title, Version: o.Version},
		&sdk.ServerOptions{Instructions: o.Instructions})
	call := handler(runtime, caller, o.OnEvent)
	for _, d := range runtime.Definitions(scope(context.Background(), caller, o.OnEvent)) {
		srv.AddTool(&sdk.Tool{Name: d.Name, Title: d.Title, Description: d.Description, InputSchema: d.Parameters}, call)
	}
	srv.AddReceivingMiddleware(func(next sdk.MethodHandler) sdk.MethodHandler {
		return func(ctx context.Context, method string, req sdk.Request) (sdk.Result, error) {
			if r, ok := req.(*sdk.CallToolRequest); ok {
				return call(ctx, r)
			}
			return next(ctx, method, req)
		}
	})
	return srv
}

func handler(runtime tool.Runtime, caller any, onEvent func(tool.Event)) sdk.ToolHandler {
	return func(ctx context.Context, req *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		ctx, done := withHTTPRequestCancellation(ctx)
		defer done()
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var params sdk.CallToolParamsRaw
		if req.Params != nil {
			params = *req.Params
		}
		in := tool.Invocation{Name: params.Name, Arguments: params.Arguments}
		out, err := tool.Invoke(scope(ctx, caller, onEvent), runtime, in)
		if err != nil {
			payload := tool.ErrorJSON(err, in.Name)
			result := &sdk.CallToolResult{
				IsError: true,
				Content: []sdk.Content{&sdk.TextContent{Text: string(payload)}},
			}
			var response *tool.ResponseError
			if errors.As(err, &response) && response != nil && json.Valid(response.JSON) {
				result.StructuredContent = payload
			}
			return result, nil
		}
		return &sdk.CallToolResult{
			Content:           []sdk.Content{&sdk.TextContent{Text: string(out)}},
			StructuredContent: out,
		}, nil
	}
}

func scope(ctx context.Context, caller any, onEvent func(tool.Event)) context.Context {
	if caller != nil {
		ctx = tool.WithCaller(ctx, caller)
	}
	if onEvent != nil {
		ctx = tool.WithSink(ctx, onEvent)
	}
	return ctx
}
