package mcp

import (
	"context"
	"net/http"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

type httpRequestContextKey struct{}

// NewStatelessHTTPHandler serves a server built by NewServer or NewRuntimeServer as stateless Streamable HTTP.
// A disconnected request cancels the tool call for legacy MCP versions too.
func NewStatelessHTTPHandler(server *sdk.Server, maxRequestBodyBytes int64) http.Handler {
	handler := sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server {
		return server
	}, &sdk.StreamableHTTPOptions{
		Stateless: true, JSONResponse: true, MaxRequestBodyBytes: maxRequestBodyBytes,
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := context.WithValue(r.Context(), httpRequestContextKey{}, r.Context())
		handler.ServeHTTP(w, r.WithContext(ctx))
	})
}

func withHTTPRequestCancellation(ctx context.Context) (context.Context, func()) {
	request, ok := ctx.Value(httpRequestContextKey{}).(context.Context)
	if !ok {
		return ctx, func() {}
	}
	// The SDK detaches legacy stateless calls from their HTTP request.
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(request, cancel)
	if request.Err() != nil {
		cancel()
	}
	return ctx, func() {
		stop()
		cancel()
	}
}
