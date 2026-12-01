package mcplog

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// callTool runs one tools/call through a server using Middleware and returns
// the one log line it wrote for tools/call. A failed call is not a test
// failure, since some tests call tools that fail on purpose.
func callTool(t *testing.T, name string) map[string]any {
	t.Helper()
	ctx := context.Background()
	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	server := mcp.NewServer(&mcp.Implementation{Name: "test"}, nil)
	server.AddReceivingMiddleware(Middleware(logger))
	mcp.AddTool(server, &mcp.Tool{Name: "ok"}, func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, struct{}, error) {
		return nil, struct{}{}, nil
	})
	mcp.AddTool(server, &mcp.Tool{Name: "fails"}, func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, struct{}, error) {
		return nil, struct{}{}, errors.New("akeyless returned 401")
	})

	st, ct := mcp.NewInMemoryTransports()
	if _, err := server.Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "client"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cs.Close() }()
	_, _ = cs.CallTool(ctx, &mcp.CallToolParams{Name: name})

	var lines []map[string]any
	for _, l := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		var m map[string]any
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatalf("log line is not JSON: %q", l)
		}
		if m["method"] == "tools/call" {
			lines = append(lines, m)
		}
	}
	if len(lines) != 1 {
		t.Fatalf("want one tools/call line, got %d: %s", len(lines), buf.String())
	}
	return lines[0]
}

func TestMiddleware(t *testing.T) {
	tests := []struct {
		name      string
		tool      string
		wantLevel string
		wantError string // empty means no error field
	}{
		{name: "successful call", tool: "ok", wantLevel: "INFO"},
		{name: "failed tool", tool: "fails", wantLevel: "ERROR", wantError: "akeyless returned 401"},
		// An unknown tool is a protocol error: the SDK hands the middleware a nil
		// *CallToolResult, which must be logged, not dereferenced
		{name: "unknown tool", tool: "nope", wantLevel: "ERROR", wantError: "nope"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			line := callTool(t, tt.tool)
			if line["level"] != tt.wantLevel || line["tool"] != tt.tool {
				t.Errorf("unexpected line: %v", line)
			}
			if _, ok := line["duration_ms"]; !ok {
				t.Errorf("no duration_ms: %v", line)
			}
			msg, _ := line["error"].(string)
			if tt.wantError == "" && line["error"] != nil || !strings.Contains(msg, tt.wantError) {
				t.Errorf("error = %v, want it to contain %q", line["error"], tt.wantError)
			}
		})
	}
}
