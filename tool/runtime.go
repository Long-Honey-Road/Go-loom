package tool

import (
	"context"
	"encoding/json"
)

// Runtime supplies tool definitions and executes named calls for an agent or client.
// It owns validation and authorization for the tools it exposes.
type Runtime interface {
	Definitions(ctx context.Context) []Definition
	Call(ctx context.Context, call Invocation) (json.RawMessage, error)
}

// Definition describes a tool independently of the model or transport.
type Definition struct {
	Name        string
	Title       string
	Description string
	Parameters  json.RawMessage
}

// Invocation carries a tool name and its JSON arguments.
type Invocation struct {
	Name      string
	Arguments json.RawMessage
}

// Invoke normalizes omitted arguments and sets the tool name for emitted events.
func Invoke(ctx context.Context, runtime Runtime, in Invocation) (json.RawMessage, error) {
	if len(in.Arguments) == 0 {
		in.Arguments = json.RawMessage(`{}`)
	}
	return runtime.Call(withTool(ctx, in.Name), in)
}

// Runtime exposes the set through the shared tool contract with policy p.
func (s Set) Runtime(p Policy) Runtime {
	return setRuntime{set: s, policy: p}
}

type setRuntime struct {
	set    Set
	policy Policy
}

func (r setRuntime) Definitions(ctx context.Context) []Definition {
	return r.set.definitions(ctx, r.policy)
}

func (r setRuntime) Call(ctx context.Context, in Invocation) (json.RawMessage, error) {
	return r.set.Call(ctx, r.policy, in.Name, in.Arguments)
}
