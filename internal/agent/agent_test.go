package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/isink17/codegraph/internal/limits"
)

func TestRunRejectsForbiddenToolBeforeDispatch(t *testing.T) {
	called := false
	llm := func(context.Context, string) (string, error) {
		return "Thought: mutate\nAction: update_graph\nArgs: {}", nil
	}
	call := func(context.Context, string, json.RawMessage) (map[string]any, error) {
		called = true
		return nil, nil
	}
	result, err := New(llm, call, 1).Run(context.Background(), "mutate")
	if err != nil {
		t.Fatal(err)
	}
	if called {
		t.Fatal("forbidden action reached dispatcher")
	}
	if !strings.Contains(result.Steps[0].Result, "not available to the agent") {
		t.Fatalf("result = %q", result.Steps[0].Result)
	}
}

func TestNewMaxStepsBoundary(t *testing.T) {
	llm := func(context.Context, string) (string, error) { return "Thought: done\nAnswer: done", nil }
	for _, tc := range []struct{ requested, want int }{{limits.MaxAgentSteps, limits.MaxAgentSteps}, {limits.MaxAgentSteps + 1, limits.MaxAgentSteps}} {
		if got := New(llm, nil, tc.requested).maxSteps; got != tc.want {
			t.Fatalf("maxSteps(%d) = %d, want %d", tc.requested, got, tc.want)
		}
	}
}

func TestRunDispatchesOnlyAllowedToolsAcrossSteps(t *testing.T) {
	responses := []string{
		"Thought: recurse\nAction: agentic_query\nArgs: {}",
		"Thought: mutate\nAction: session_log\nArgs: {}",
		"Thought: unknown\nAction: nope\nArgs: {}",
		"Thought: inspect\nAction: find_symbol\nArgs: {\"query\":\"X\"}",
		"Thought: done\nAnswer: ok",
	}
	i := 0
	var calls []string
	llm := func(context.Context, string) (string, error) { r := responses[i]; i++; return r, nil }
	call := func(_ context.Context, name string, _ json.RawMessage) (map[string]any, error) {
		calls = append(calls, name)
		return map[string]any{"ok": true}, nil
	}
	res, err := New(llm, call, len(responses)).Run(context.Background(), "query")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Answer, "ok") || strings.Join(calls, ",") != "find_symbol" {
		t.Fatalf("answer=%q calls=%v", res.Answer, calls)
	}
}
