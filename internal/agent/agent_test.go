package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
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
	if got := New(llm, nil, 21).maxSteps; got != 20 {
		t.Fatalf("maxSteps = %d, want 20", got)
	}
}
