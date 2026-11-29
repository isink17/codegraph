package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/isink17/codegraph/internal/indexer"
	"github.com/isink17/codegraph/internal/parser"
	goparser "github.com/isink17/codegraph/internal/parser/golang"
	"github.com/isink17/codegraph/internal/query"
	"github.com/isink17/codegraph/internal/store"
)

func TestServeInitializeAndGraphStats(t *testing.T) {
	ctx := context.Background()
	repoRoot := t.TempDir()
	writeRepoFile(t, repoRoot, "main.go", `package main

func main() {}
`)

	s := openTestStore(t)
	defer s.Close()

	idx := indexer.New(s, parser.NewRegistry(goparser.New()), nil)
	repo, err := s.UpsertRepo(ctx, repoRoot)
	if err != nil {
		t.Fatalf("UpsertRepo() error = %v", err)
	}
	if _, err := idx.Index(ctx, indexer.Options{RepoRoot: repoRoot}); err != nil {
		t.Fatalf("Index() error = %v", err)
	}

	server := NewServer(repoRoot, repo.ID, s, idx, query.New(s, nil), io.Discard)
	input := bytes.NewBuffer(nil)
	writeFrameToBuffer(t, input, map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "initialize",
		"params":  map[string]any{},
	})
	writeFrameToBuffer(t, input, map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "graph_stats",
			"arguments": map[string]any{},
		},
	})

	var output bytes.Buffer
	if err := server.Serve(ctx, input, &output, io.Discard); err != nil {
		t.Fatalf("Serve() error = %v", err)
	}

	responses := readAllFrames(t, &output)
	if len(responses) != 2 {
		t.Fatalf("response count = %d, want 2", len(responses))
	}

	initResult := responses[0]["result"].(map[string]any)
	if initResult["protocolVersion"] != "2024-11-05" {
		t.Fatalf("protocolVersion = %v, want 2024-11-05", initResult["protocolVersion"])
	}

	toolResult := responses[1]["result"].(map[string]any)
	if got := toolResult["isError"]; got != false {
		t.Fatalf("isError = %v, want false", got)
	}
	contentArr := toolResult["content"].([]any)
	if len(contentArr) == 0 {
		t.Fatal("expected content array to be non-empty")
	}
	textEntry := contentArr[0].(map[string]any)
	var parsed map[string]any
	if err := json.Unmarshal([]byte(textEntry["text"].(string)), &parsed); err != nil {
		t.Fatalf("json.Unmarshal(content text) error = %v", err)
	}
	data := parsed["data"].(map[string]any)
	if got := int(data["files"].(float64)); got != 1 {
		t.Fatalf("files = %d, want 1", got)
	}
	// freshness is additive: every pre-existing key is still there.
	for _, key := range []string{"repo_root", "repo_id", "files", "symbols", "references", "edges", "dirty_files", "last_scan_id", "last_indexed_at", "languages"} {
		if _, ok := data[key]; !ok {
			t.Fatalf("graph_stats lost key %q: %v", key, data)
		}
	}
	freshness, ok := data["freshness"].(map[string]any)
	if !ok {
		t.Fatalf("graph_stats has no freshness object: %v", data)
	}
	// A completed scan, no queue, no Git anchor: nothing known stale, and
	// never "fresh".
	if freshness["state"] != "no_known_staleness" || freshness["watcher"] != "not_in_this_process" || freshness["filesystem"] != "not_checked" {
		t.Fatalf("freshness = %v", freshness)
	}
	worktree := freshness["worktree"].(map[string]any)
	if worktree["head_at_index"] != "unknown" || worktree["head_changed"] != "unknown" {
		t.Fatalf("worktree = %v", worktree)
	}
}

func TestServeReadOnlyResources(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	writeRepoFile(t, root, "main.go", "package main\nfunc main() {}\n")
	s := openTestStore(t)
	defer s.Close()
	idx := indexer.New(s, parser.NewRegistry(goparser.New()), nil)
	repo, err := s.UpsertRepo(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := idx.Index(ctx, indexer.Options{RepoRoot: root}); err != nil {
		t.Fatal(err)
	}
	server := NewServer(root, repo.ID, s, idx, query.New(s, nil), io.Discard)
	input := bytes.NewBuffer(nil)
	writeFrameToBuffer(t, input, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": map[string]any{}})
	writeFrameToBuffer(t, input, map[string]any{"jsonrpc": "2.0", "id": 2, "method": "resources/list", "params": map[string]any{}})
	uri := fmt.Sprintf("codegraph://repository/%d/freshness", repo.ID)
	writeFrameToBuffer(t, input, map[string]any{"jsonrpc": "2.0", "id": 3, "method": "resources/read", "params": map[string]any{"uri": uri}})
	writeFrameToBuffer(t, input, map[string]any{"jsonrpc": "2.0", "id": 4, "method": "resources/read", "params": map[string]any{"uri": "codegraph://repository/999/freshness"}})
	writeFrameToBuffer(t, input, map[string]any{"jsonrpc": "2.0", "id": 5, "method": "resources/read", "params": map[string]any{"uri": "codegraph://repository/1/../escape"}})
	writeFrameToBuffer(t, input, map[string]any{"jsonrpc": "2.0", "id": 6, "method": "resources/subscribe", "params": map[string]any{"uri": uri}})
	var output bytes.Buffer
	if err := server.Serve(ctx, input, &output, io.Discard); err != nil {
		t.Fatal(err)
	}
	responses := readAllFrames(t, &output)
	capabilities := responses[0]["result"].(map[string]any)["capabilities"].(map[string]any)
	if _, ok := capabilities["resources"]; !ok {
		t.Fatalf("missing resources capability: %v", capabilities)
	}
	listed := responses[1]["result"].(map[string]any)["resources"].([]any)
	if len(listed) != 3 {
		t.Fatalf("resources = %v", listed)
	}
	contents := responses[2]["result"].(map[string]any)["contents"].([]any)
	if len(contents) != 1 || !strings.Contains(contents[0].(map[string]any)["text"].(string), `"state"`) {
		t.Fatalf("freshness contents = %v", contents)
	}
	if responses[3]["error"].(map[string]any)["code"] != float64(-32002) {
		t.Fatalf("isolation error = %v", responses[3])
	}
	if responses[4]["error"].(map[string]any)["code"] != float64(-32002) || responses[5]["error"].(map[string]any)["code"] != float64(-32601) {
		t.Fatalf("invalid/unsupported resource errors = %v, %v", responses[4], responses[5])
	}
}

func TestSupportedLanguagesTool(t *testing.T) {
	ctx := context.Background()
	repoRoot := t.TempDir()
	s := openTestStore(t)
	defer s.Close()

	idx := indexer.New(s, parser.NewRegistry(goparser.New()), nil)
	repo, err := s.UpsertRepo(ctx, repoRoot)
	if err != nil {
		t.Fatalf("UpsertRepo() error = %v", err)
	}
	server := NewServer(repoRoot, repo.ID, s, idx, query.New(s, nil), io.Discard)

	input := bytes.NewBuffer(nil)
	writeFrameToBuffer(t, input, map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "supported_languages",
			"arguments": map[string]any{},
		},
	})
	var output bytes.Buffer
	if err := server.Serve(ctx, input, &output, io.Discard); err != nil {
		t.Fatalf("Serve() error = %v", err)
	}
	responses := readAllFrames(t, &output)
	if len(responses) != 1 {
		t.Fatalf("response count = %d, want 1", len(responses))
	}
	result := responses[0]["result"].(map[string]any)
	if got := result["isError"]; got != false {
		t.Fatalf("isError = %v, want false", got)
	}
	contentArr := result["content"].([]any)
	if len(contentArr) == 0 {
		t.Fatal("expected content array to be non-empty")
	}
	textEntry := contentArr[0].(map[string]any)
	var parsed map[string]any
	if err := json.Unmarshal([]byte(textEntry["text"].(string)), &parsed); err != nil {
		t.Fatalf("json.Unmarshal(content text) error = %v", err)
	}
	langData := parsed["data"].(map[string]any)
	capabilities := langData["capabilities"].([]any)
	if len(capabilities) != 1 {
		t.Fatalf("capabilities = %v, want the registry's one language", capabilities)
	}
	if collisions, ok := langData["extension_collisions"].([]any); !ok || len(collisions) != 0 {
		t.Fatalf("extension_collisions = %v, want an empty registry collision report", langData["extension_collisions"])
	}
	languages := langData["languages"].([]any)
	if len(languages) == 0 {
		t.Fatalf("languages = %v, want non-empty", languages)
	}
	// Pinned public contract: the pre-existing fields stay, and every
	// entry additionally discloses which parser serves the language and whether
	// it produces call edges, so a client can tell a degraded index apart from a
	// complete one without guessing from the build.
	entry := languages[0].(map[string]any)
	if _, ok := entry["language"]; !ok {
		t.Fatalf("entry = %v, missing language", entry)
	}
	if _, ok := entry["extensions"]; !ok {
		t.Fatalf("entry = %v, missing extensions", entry)
	}
	if got, ok := entry["parser_profile"].(string); !ok || got != "go-ast:go:v6" {
		t.Fatalf("parser_profile = %v, want go-ast:go:v6", entry["parser_profile"])
	}
	if got, ok := entry["call_edges"].(bool); !ok || !got {
		t.Fatalf("call_edges = %v, want true", entry["call_edges"])
	}
}

func TestServeMalformedJSONReturnsParseErrorAndContinues(t *testing.T) {
	ctx := context.Background()
	repoRoot := t.TempDir()
	s := openTestStore(t)
	defer s.Close()
	idx := indexer.New(s, parser.NewRegistry(goparser.New()), nil)
	repo, err := s.UpsertRepo(ctx, repoRoot)
	if err != nil {
		t.Fatalf("UpsertRepo() error = %v", err)
	}
	server := NewServer(repoRoot, repo.ID, s, idx, query.New(s, nil), io.Discard)

	var input bytes.Buffer
	input.WriteString("not-json\n")
	input.WriteString("\n")
	writeFrameToBuffer(t, &input, map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "initialize",
		"params":  map[string]any{},
	})
	var output bytes.Buffer
	if err := server.Serve(ctx, &input, &output, io.Discard); err != nil {
		t.Fatalf("Serve() error = %v", err)
	}
	responses := readAllFrames(t, &output)
	if len(responses) != 2 {
		t.Fatalf("response count = %d, want 2", len(responses))
	}
	if _, ok := responses[0]["error"]; !ok {
		t.Fatalf("first response should be parse error, got: %v", responses[0])
	}
	if _, ok := responses[1]["result"]; !ok {
		t.Fatalf("second response should be initialize result, got: %v", responses[1])
	}
}

func TestToolValidationRejectsMissingQuery(t *testing.T) {
	ctx := context.Background()
	repoRoot := t.TempDir()
	s := openTestStore(t)
	defer s.Close()
	idx := indexer.New(s, parser.NewRegistry(goparser.New()), nil)
	repo, err := s.UpsertRepo(ctx, repoRoot)
	if err != nil {
		t.Fatalf("UpsertRepo() error = %v", err)
	}
	server := NewServer(repoRoot, repo.ID, s, idx, query.New(s, nil), io.Discard)

	var input bytes.Buffer
	writeFrameToBuffer(t, &input, map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "find_symbol",
			"arguments": map[string]any{},
		},
	})
	var output bytes.Buffer
	if err := server.Serve(ctx, &input, &output, io.Discard); err != nil {
		t.Fatalf("Serve() error = %v", err)
	}
	responses := readAllFrames(t, &output)
	if len(responses) != 1 {
		t.Fatalf("response count = %d, want 1", len(responses))
	}
	result := responses[0]["result"].(map[string]any)
	if result["isError"] != true {
		t.Fatalf("expected tool error response, got %v", result)
	}
}

func openTestStore(t *testing.T) *store.Store {
	t.Helper()
	s, err := store.Open(filepath.Join(t.TempDir(), "graph.sqlite"))
	if err != nil {
		t.Fatalf("store.Open() error = %v", err)
	}
	return s
}

func writeRepoFile(t *testing.T, repoRoot, relativePath, content string) {
	t.Helper()
	path := filepath.Join(repoRoot, relativePath)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("MkdirAll(%q) error = %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile(%q) error = %v", path, err)
	}
}

func writeFrameToBuffer(t *testing.T, buf *bytes.Buffer, payload any) {
	t.Helper()
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("json.Marshal() error = %v", err)
	}
	buf.Write(body)
	buf.WriteByte('\n')
}

func readAllFrames(t *testing.T, buf *bytes.Buffer) []map[string]any {
	t.Helper()
	reader := bufio.NewReader(buf)
	var responses []map[string]any
	for {
		body, err := readFrame(reader)
		if err == io.EOF {
			return responses
		}
		if err != nil {
			t.Fatalf("readFrame() error = %v", err)
		}
		if len(body) == 0 {
			continue
		}
		var decoded map[string]any
		if err := json.Unmarshal(body, &decoded); err != nil {
			t.Fatalf("json.Unmarshal() error = %v", err)
		}
		responses = append(responses, decoded)
	}
}

// An uninitialized server answers nothing from a graph and creates its
// database only when index_repo, for its own repository, asks for it.
func TestUninitializedServerOpensOnlyOnIndexRepo(t *testing.T) {
	ctx := context.Background()
	repoRoot := t.TempDir()
	writeRepoFile(t, repoRoot, "main.go", "package main\n\nfunc main() {}\n")
	other := t.TempDir()

	opens := 0
	var opened *store.Store
	server := NewUninitializedServer(repoRoot, func(ctx context.Context) (Backend, error) {
		opens++
		s := openTestStore(t)
		opened = s
		repo, err := s.UpsertRepo(ctx, repoRoot)
		if err != nil {
			return Backend{}, err
		}
		return Backend{RepoID: repo.ID, Store: s, Indexer: indexer.New(s, parser.NewRegistry(goparser.New()), nil), Query: query.New(s, nil)}, nil
	}, io.Discard)
	t.Cleanup(func() {
		if opened != nil {
			_ = opened.Close()
		}
	})

	for _, call := range []struct{ name, args string }{
		{"find_symbol", `{"query":"main"}`},
		{"graph_stats", `{}`},
		{"update_graph", `{}`},
	} {
		if _, err := server.callTool(ctx, call.name, json.RawMessage(call.args)); err == nil || !bytes.Contains([]byte(err.Error()), []byte("not indexed yet")) {
			t.Errorf("%s error = %v, want not indexed", call.name, err)
		}
	}
	if err := server.SetToolMode(ToolModeGateway); err != nil {
		t.Fatal(err)
	}
	for _, call := range []struct{ name, args string }{
		{"find_symbol", `{"query":"main","format":"compact"}`},
		{"tool_call", `{"name":"find_callers","arguments":{"symbol":"main"}}`},
		{"tool_call", `{"name":"find_callers","arguments":{"symbol":"main","format":"compact"}}`},
	} {
		if _, err := server.callToolText(ctx, call.name, json.RawMessage(call.args)); err == nil || !bytes.Contains([]byte(err.Error()), []byte("not indexed yet")) {
			t.Errorf("%s %s error = %v, want not indexed", call.name, call.args, err)
		}
	}
	if _, err := server.callTool(ctx, "index_repo", json.RawMessage(`{"repo_root":`+mustJSONString(t, other)+`}`)); err == nil {
		t.Error("index_repo accepted another repository")
	}
	if opens != 0 {
		t.Fatalf("database opened %d times before an accepted index_repo", opens)
	}

	if _, err := server.callTool(ctx, "index_repo", json.RawMessage(`{}`)); err != nil {
		t.Fatalf("index_repo: %v", err)
	}
	if _, err := server.callTool(ctx, "find_symbol", json.RawMessage(`{"query":"main"}`)); err != nil {
		t.Fatalf("find_symbol after index_repo: %v", err)
	}
	if _, err := server.callTool(ctx, "index_repo", json.RawMessage(`{}`)); err != nil || opens != 1 {
		t.Fatalf("second index_repo: err %v, opens %d, want the opened database reused", err, opens)
	}
}

func mustJSONString(t *testing.T, s string) string {
	t.Helper()
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestInactiveServerRefusesEveryToolWithoutOpening(t *testing.T) {
	ctx := context.Background()
	server := NewInactiveServer("no active repository: start serve with --repo-root", io.Discard)
	if err := server.SetToolMode(ToolModeGateway); err != nil {
		t.Fatal(err)
	}
	for _, call := range []struct{ name, args string }{
		{"index_repo", `{}`},
		{"update_graph", `{}`},
		{"find_symbol", `{"query":"main","format":"compact"}`},
		{"tool_call", `{"name":"graph_stats","arguments":{}}`},
	} {
		if _, err := server.callToolText(ctx, call.name, json.RawMessage(call.args)); err == nil || !bytes.Contains([]byte(err.Error()), []byte("no active repository")) {
			t.Errorf("%s error = %v, want the inactive reason", call.name, err)
		}
	}
	if len(server.toolDefinitions()) == 0 {
		t.Fatal("inactive server advertises no tools")
	}
}
