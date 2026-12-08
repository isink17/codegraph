package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/isink17/codegraph/internal/agent"
	"github.com/isink17/codegraph/internal/compactfmt"
	"github.com/isink17/codegraph/internal/constraints"
	"github.com/isink17/codegraph/internal/detail"
	"github.com/isink17/codegraph/internal/diff"
	"github.com/isink17/codegraph/internal/editsafety"
	"github.com/isink17/codegraph/internal/framework"
	"github.com/isink17/codegraph/internal/graph"
	"github.com/isink17/codegraph/internal/graphaudit"
	"github.com/isink17/codegraph/internal/indexer"
	"github.com/isink17/codegraph/internal/limits"
	"github.com/isink17/codegraph/internal/query"
	"github.com/isink17/codegraph/internal/store"
	"github.com/isink17/codegraph/internal/usage"
	"github.com/isink17/codegraph/internal/version"
)

type Server struct {
	repoRoot string
	repoID   int64
	store    *store.Store
	indexer  *indexer.Indexer
	query    *query.Service
	errOut   io.Writer
	agentCfg agent.OllamaLLMConfig
	toolMode ToolMode
	// usage is this server's local context meter. One server lifetime is one
	// metering session; nothing about it is persisted, exported, or reported.
	usage *usage.Meter
	// open creates the graph database of a server started without one. It is
	// nil once the server has a store.
	open func(context.Context) (Backend, error)
	// inactive explains why a server has no repository at all; every tool,
	// index_repo included, answers with it.
	inactive string
}

// Backend is the opened graph database of the server's repository.
type Backend struct {
	RepoID  int64
	Store   *store.Store
	Indexer *indexer.Indexer
	Query   *query.Service
}

// NewUninitializedServer builds a server for a repository that has no graph
// database yet. It answers initialize and tools/list without touching disk, and
// every tool reports "not indexed" until index_repo calls open. Only index_repo
// initializes: a query or an update must never be how a graph comes to exist.
func NewUninitializedServer(repoRoot string, open func(context.Context) (Backend, error), errOut io.Writer) *Server {
	s := NewServer(repoRoot, 0, nil, nil, nil, errOut)
	s.open = open
	return s
}

// NewInactiveServer builds a server that has no repository. It answers
// initialize and tools/list so the client connects and the model can read why,
// and refuses every tool with reason. It never opens or creates a database.
func NewInactiveServer(reason string, errOut io.Writer) *Server {
	s := NewServer("", 0, nil, nil, nil, errOut)
	s.inactive = reason
	return s
}

// uninitializedTools may run before the server has a store: index_repo creates
// it, update_graph refuses with the same advice, and usage_stats reads only
// the in-process meter.
var uninitializedTools = map[string]bool{"index_repo": true, "update_graph": true, "usage_stats": true}

func (s *Server) notIndexedError() error {
	if s.inactive != "" {
		return errors.New(s.inactive)
	}
	return fmt.Errorf("%s is not indexed yet: call index_repo to build its graph, or run `codegraph index %s`", s.repoRoot, s.repoRoot)
}

func (s *Server) initialize(ctx context.Context) error {
	b, err := s.open(ctx)
	if err != nil {
		return err
	}
	s.repoID, s.store, s.indexer, s.query, s.open = b.RepoID, b.Store, b.Indexer, b.Query, nil
	return nil
}

// NewServer builds an MCP server. repoRoot is the active repository root,
// resolved once by the CLI at startup; every tool on this server, indexing
// included, operates on that repository for the server's lifetime.
//
// The tool surface defaults to ToolModeFull, so a server built without an
// explicit mode advertises exactly what it advertised before gateway mode existed.
func NewServer(repoRoot string, repoID int64, s *store.Store, idx *indexer.Indexer, q *query.Service, errOut io.Writer) *Server {
	return &Server{
		repoRoot: repoRoot, repoID: repoID,
		store: s, indexer: idx, query: q, errOut: errOut,
		toolMode: ToolModeFull,
		usage:    usage.New(string(ToolModeFull), nil),
	}
}

// SetAgentConfig configures the LLM backend for the agentic_query tool.
func (s *Server) SetAgentConfig(baseURL, model string) {
	s.agentCfg = agent.OllamaLLMConfig{BaseURL: baseURL, Model: model}
}

// SetToolMode selects which tool surface `tools/list` advertises. An empty mode
// is the default.
//
// Call it during setup, before Serve: the field is a plain one, so changing the
// mode while Serve is reading from another goroutine is a data race. Nothing on
// the tool surface calls this, which is the property that matters -- a gateway
// client cannot promote itself to the full surface, because no tool can reach
// this method.
func (s *Server) SetToolMode(mode ToolMode) error {
	parsed, err := ParseToolMode(string(mode))
	if err != nil {
		return err
	}
	s.toolMode = parsed
	s.usage.SetToolMode(string(parsed))
	return nil
}

// ToolMode reports the surface this server advertises.
func (s *Server) ToolMode() ToolMode {
	if s.toolMode == "" {
		return ToolModeFull
	}
	return s.toolMode
}

// toolDefinitions is the `tools/list` payload for this server's mode.
func (s *Server) toolDefinitions() []map[string]any {
	if s.ToolMode() == ToolModeGateway {
		return gatewayToolDefinitions
	}
	return staticToolDefinitions
}

// toolDefinitionsBytes is the serialized size of that payload, precomputed at
// initialization so metering a `tools/list` costs a field read.
func (s *Server) toolDefinitionsBytes() int {
	if s.ToolMode() == ToolModeGateway {
		return gatewayToolDefinitionsBytes
	}
	return staticToolDefinitionsBytes
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      any             `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type rpcResponse struct {
	JSONRPC string         `json:"jsonrpc"`
	ID      any            `json:"id,omitempty"`
	Result  map[string]any `json:"result,omitempty"`
	Error   *rpcError      `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type toolArgSpec struct {
	properties map[string]string
	required   []string
}

type pageRequest struct {
	Limit  int `json:"limit"`
	Offset int `json:"offset"`
}

// Serve reads JSON-RPC requests from `in` and writes responses to `out`,
// framed per the MCP stdio transport: one JSON object per line, terminated
// by '\n', with no embedded newlines in the JSON itself.
func (s *Server) Serve(ctx context.Context, in io.Reader, out, errOut io.Writer) error {
	reader := bufio.NewReader(in)
	for {
		msg, err := readFrame(reader)
		if err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
		if len(msg) == 0 {
			continue
		}
		var req rpcRequest
		if err := json.Unmarshal(msg, &req); err != nil {
			writeResponse(out, rpcResponse{JSONRPC: "2.0", Error: &rpcError{Code: -32700, Message: err.Error()}})
			continue
		}
		resp, shouldRespond := s.handle(ctx, req)
		if !shouldRespond {
			continue
		}
		if err := writeResponse(out, resp); err != nil {
			return err
		}
	}
}

func (s *Server) handle(ctx context.Context, req rpcRequest) (rpcResponse, bool) {
	switch req.Method {
	case "initialize":
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"protocolVersion": "2024-11-05",
				"serverInfo": map[string]any{
					"name":    "codegraph",
					"version": version.Current(),
				},
				"capabilities": map[string]any{
					"tools":     map[string]any{},
					"resources": map[string]any{},
				},
			},
		}, true
	case "notifications/initialized":
		return rpcResponse{}, false
	case "tools/list":
		// Discovery is charged before a session asks anything, so it is metered as
		// a first-class event and every repeat call is counted again.
		s.usage.RecordToolsList(len(req.Params), s.toolDefinitionsBytes())
		return rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{"tools": s.toolDefinitions()}}, true
	case "resources/list":
		return s.listResources(req.ID)
	case "resources/read":
		return s.readResource(ctx, req.ID, req.Params)
	case "tools/call":
		var params struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil {
			// Undecodable params never name a tool, but the model still reads the
			// rejection, so it is booked against the unknown bucket rather than lost.
			// The error OBJECT is what it reads, measured the same way the tool error
			// document below is -- only the JSON-RPC envelope around it is excluded.
			rpcErr := rpcError{Code: -32602, Message: err.Error()}
			errBytes, marshalErr := json.Marshal(rpcErr)
			if marshalErr != nil {
				errBytes = nil
			}
			s.usage.RecordToolCall(usage.Key{Tool: usage.UnknownTool, Via: usage.ViaDirect},
				len(req.Params), len(errBytes), true)
			return rpcResponse{JSONRPC: "2.0", ID: req.ID, Error: &rpcErr}, true
		}
		// The arguments object is the model-authored half of the exchange, measured
		// as the bytes that arrived. For a gateway call that object is the tool_call
		// wrapper, which is exactly the indirection overhead the report should show.
		rec := newCallMeter(params.Name)
		text, err := s.callToolText(withCallMeter(ctx, rec), params.Name, params.Arguments)
		if err != nil {
			// Marshal the error document rather than splicing the message into a
			// JSON literal: a message containing a quote (an argument name, a
			// symbol, a cursor) used to produce a payload the client could not
			// parse at all, turning a clear tool error into a protocol error.
			errPayload, marshalErr := json.Marshal(map[string]any{"ok": false, "error": err.Error()})
			if marshalErr != nil {
				errPayload = []byte(`{"ok":false,"error":"tool call failed"}`)
			}
			// A failed call still spent context: the error document is what the model
			// reads in place of a result, so it is measured the same way.
			s.usage.RecordToolCall(rec.key(), len(params.Arguments), len(errPayload), true)
			return rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{
				"content": []map[string]any{{"type": "text", "text": string(errPayload)}},
				"isError": true,
			}}, true
		}
		// Measured after the content exists and before it is framed: len() of the
		// text the model receives, not of the JSON-RPC line that carries it.
		s.usage.RecordToolCall(rec.key(), len(params.Arguments), len(text), false)
		return rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{
			"content": []map[string]any{{"type": "text", "text": text}},
			"isError": false,
		}}, true
	default:
		if strings.HasPrefix(req.Method, "notifications/") {
			return rpcResponse{}, false
		}
		fmt.Fprintf(s.errOut, "codegraph: unhandled MCP method: %s\n", req.Method)
		return rpcResponse{JSONRPC: "2.0", ID: req.ID, Error: &rpcError{Code: -32601, Message: "method not found"}}, true
	}
}

const resourceSchemaVersion = "codegraph.resource/v1"

func (s *Server) listResources(id any) (rpcResponse, bool) {
	if s.store == nil || s.repoID == 0 {
		return rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: -32002, Message: s.notIndexedError().Error()}}, true
	}
	base := fmt.Sprintf("codegraph://repository/%d", s.repoID)
	resources := []map[string]any{
		{"uri": base + "/metadata", "name": "repository-metadata", "description": "Current indexed repository identity and resource schema.", "mimeType": "application/json"},
		{"uri": base + "/freshness", "name": "repository-freshness", "description": "Authoritative persisted scan and watcher freshness state.", "mimeType": "application/json"},
		{"uri": base + "/capabilities", "name": "repository-capabilities", "description": "Persisted repository and language graph capabilities.", "mimeType": "application/json"},
	}
	return rpcResponse{JSONRPC: "2.0", ID: id, Result: map[string]any{"resources": resources}}, true
}

func (s *Server) readResource(ctx context.Context, id any, raw json.RawMessage) (rpcResponse, bool) {
	var params struct {
		URI string `json:"uri"`
	}
	if err := json.Unmarshal(raw, &params); err != nil || params.URI == "" {
		return rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: -32602, Message: "resources/read requires a non-empty uri"}}, true
	}
	prefix := fmt.Sprintf("codegraph://repository/%d/", s.repoID)
	if s.store == nil || s.repoID == 0 {
		return rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: -32002, Message: s.notIndexedError().Error()}}, true
	}
	if !strings.HasPrefix(params.URI, prefix) || strings.Contains(params.URI[len(prefix):], "/") {
		return rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: -32002, Message: "unknown resource uri"}}, true
	}
	kind := strings.TrimPrefix(params.URI, prefix)
	var value any
	var err error
	switch kind {
	case "metadata":
		stats, e := s.store.Stats(ctx, s.repoID)
		err = e
		if e == nil {
			value = map[string]any{"repository_id": s.repoID, "indexed": true, "languages": stats.Languages}
		}
	case "freshness":
		value, err = s.store.FreshnessStatus(ctx, s.repoID)
	case "capabilities":
		value, err = s.store.GraphCapability(ctx, s.repoID)
	default:
		return rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: -32002, Message: "unknown resource uri"}}, true
	}
	if err != nil {
		return rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: -32002, Message: err.Error()}}, true
	}
	data, err := json.Marshal(map[string]any{"schema": resourceSchemaVersion, "data": value})
	if err != nil {
		return rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: -32603, Message: err.Error()}}, true
	}
	return rpcResponse{JSONRPC: "2.0", ID: id, Result: map[string]any{"contents": []map[string]any{{"uri": params.URI, "mimeType": "application/json", "text": string(data)}}}}, true
}

// callTool validates one tool call and answers it as the JSON success envelope.
//
// It is the in-process entry point for agentic_query's tool loop, which consumes
// the envelope as a map, so this path returns JSON and only JSON. Requesting
// compact here is refused rather than ignored: a caller that asked for an
// encoding and silently received another has no way to tell.
//
// The MCP surface goes through callToolContent instead, which validates once and
// then calls dispatchTool directly, so a tool call is never validated twice.
//
// Do not route this path through callToolContent. Beyond the double validation,
// callToolContent is where the usage meter attributes a call: an inner tool run
// by agentic_query's loop would overwrite the outer record's tool, format, and
// detail, silently reporting an agentic_query call as whatever tool it happened
// to run last. An inner call is not model-visible, and is correctly charged in
// full to the agentic_query response that reports it.
func (s *Server) callTool(ctx context.Context, name string, raw json.RawMessage) (map[string]any, error) {
	if err := validateToolArguments(name, raw); err != nil {
		return nil, err
	}
	format, err := formatArgument(raw)
	if err != nil {
		return nil, err
	}
	if format != compactfmt.FormatJSON {
		return nil, fmt.Errorf("format %q is available to MCP clients only; this call path returns %q",
			format, compactfmt.FormatJSON)
	}
	return s.dispatchTool(ctx, name, raw)
}

// dispatchTool routes a tool call to its handler and returns the JSON envelope.
// Arguments must already be validated: every caller validates first, so doing it
// here as well would parse the same payload twice on the hot path.
//
// Routing is a registry lookup, not a switch, so the advertised tool list and the
// set of tools that can actually answer are the same set by construction.
func (s *Server) dispatchTool(ctx context.Context, name string, raw json.RawMessage) (map[string]any, error) {
	desc, ok := dispatchableTool(name)
	if !ok {
		return nil, fmt.Errorf("unknown tool %q", name)
	}
	if s.store == nil && !uninitializedTools[name] {
		return nil, s.notIndexedError()
	}
	result, err := desc.handler(s, ctx, raw)
	if err != nil || result == nil || !disclosesLimitations(name, raw) {
		return result, err
	}
	limitations, err := s.graphLimitations(ctx)
	if err != nil {
		return nil, err
	}
	if len(limitations) > 0 {
		result["limitations"] = limitations
	}
	return result, nil
}

// relationshipTools answer from call and reference edges, so their answers are
// only as complete as the persisted graph's call capability. Each discloses the
// graph's limitations next to `data`; the field is absent when there are none,
// which leaves a call-capable graph's response byte-for-byte unchanged.
var relationshipTools = map[string]bool{
	"find_callers":       true,
	"find_callees":       true,
	"get_impact_radius":  true,
	"trace_dependencies": true,
	"find_related_tests": true,
	"find_dead_code":     true,
	"graph_analytics":    true,
}

// disclosesLimitations reports whether a call answers from relationship edges.
// context_for_task does when it expands callers, which it does unless the call
// sets include_callers=false. Its token budget covers `data` only, so the
// top-level limitations list does not change the reported estimate.
func disclosesLimitations(name string, raw json.RawMessage) bool {
	if relationshipTools[name] {
		return true
	}
	if name != "context_for_task" {
		return false
	}
	var req struct {
		IncludeCallers *bool `json:"include_callers"`
	}
	_ = json.Unmarshal(raw, &req)
	return req.IncludeCallers == nil || *req.IncludeCallers
}

// graphLimitations reads the persisted graph's limitations for this server's
// repository. A failure fails the call: a relationship answer that cannot tell
// whether it is complete must not be served as if it were.
func (s *Server) graphLimitations(ctx context.Context) ([]store.GraphLimitation, error) {
	return s.store.GraphLimitations(ctx, s.repoID)
}

func (s *Server) handleFindSymbol(ctx context.Context, raw json.RawMessage) (map[string]any, error) {
	matched, cards, err := s.symbolMatches(ctx, raw, false)
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "data": map[string]any{"matched": matched, "matches": cards}}, nil
}

func (s *Server) handleSearchSymbols(ctx context.Context, raw json.RawMessage) (map[string]any, error) {
	matched, cards, err := s.symbolMatches(ctx, raw, true)
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "data": map[string]any{"matched": matched, "matches": cards}}, nil
}

func (s *Server) handleFindCallers(ctx context.Context, raw json.RawMessage) (map[string]any, error) {
	return s.handleCallGraph(ctx, raw, true)
}

func (s *Server) handleFindCallees(ctx context.Context, raw json.RawMessage) (map[string]any, error) {
	return s.handleCallGraph(ctx, raw, false)
}

func (s *Server) handleIndexRepo(ctx context.Context, raw json.RawMessage) (map[string]any, error) {
	return s.handleIndex(ctx, raw, false)
}

func (s *Server) handleUpdateGraph(ctx context.Context, raw json.RawMessage) (map[string]any, error) {
	return s.handleIndex(ctx, raw, true)
}

func (s *Server) handleImpactRadius(ctx context.Context, raw json.RawMessage) (map[string]any, error) {
	data, err := s.impactRadiusData(ctx, raw)
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "data": data}, nil
}

func (s *Server) handleRelatedTests(ctx context.Context, raw json.RawMessage) (map[string]any, error) {
	result, err := s.relatedTests(ctx, raw)
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "data": result}, nil
}

func (s *Server) handleSearchSemantic(ctx context.Context, raw json.RawMessage) (map[string]any, error) {
	var req struct {
		Query  string `json:"query"`
		Limit  int    `json:"limit"`
		Offset int    `json:"offset"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	items, err := s.query.SemanticSearch(ctx, s.repoID, req.Query, req.Limit, req.Offset)
	return wrapData("matches", items, err)
}

func (s *Server) handleGraphStats(ctx context.Context, _ json.RawMessage) (map[string]any, error) {
	stats, err := s.query.Stats(ctx, s.repoID)
	if err != nil {
		return nil, err
	}
	freshness, err := s.store.FreshnessStatus(ctx, s.repoID)
	if err != nil {
		return nil, err
	}
	stats.Freshness = &freshness
	return map[string]any{"ok": true, "data": stats}, nil
}

func (s *Server) handleSupportedLanguages(ctx context.Context, _ json.RawMessage) (map[string]any, error) {
	data := map[string]any{
		"languages":            s.indexer.SupportedLanguages(),
		"capabilities":         s.indexer.LanguageCapabilities(),
		"extension_collisions": s.indexer.LanguageExtensionCollisions(),
	}
	// The languages above are what THIS binary parses; graph_capability is what
	// the persisted graph can answer, which a different build may have written.
	capability, err := s.store.GraphCapability(ctx, s.repoID)
	if err != nil {
		return nil, err
	}
	if capability.State != "" {
		data["graph_capability"] = capability
	}
	return map[string]any{"ok": true, "data": data}, nil
}

func (s *Server) handleListRepos(ctx context.Context, raw json.RawMessage) (map[string]any, error) {
	req, err := decodePageRequest(raw)
	if err != nil {
		return nil, err
	}
	items, err := s.store.ListRepos(ctx, req.Limit, req.Offset)
	return wrapData("repos", items, err)
}

func (s *Server) handleListScans(ctx context.Context, raw json.RawMessage) (map[string]any, error) {
	req, err := decodePageRequest(raw)
	if err != nil {
		return nil, err
	}
	items, err := s.store.ListScans(ctx, s.repoID, req.Limit, req.Offset)
	return wrapData("scans", items, err)
}

func (s *Server) handleLatestScanErrors(ctx context.Context, raw json.RawMessage) (map[string]any, error) {
	req, err := decodePageRequest(raw)
	if err != nil {
		return nil, err
	}
	items, err := s.store.LatestScanErrors(ctx, s.repoID, req.Limit, req.Offset)
	return wrapData("errors", items, err)
}

func (s *Server) handleDeadCode(ctx context.Context, raw json.RawMessage) (map[string]any, error) {
	result, err := s.deadCode(ctx, raw)
	if err != nil {
		return nil, err
	}
	data := map[string]any{"dead_code": result.Items}
	// Absent rather than empty, so a call-capable graph's response is unchanged.
	if len(result.Skipped) > 0 {
		data["skipped_languages"] = result.Skipped
	}
	return map[string]any{"ok": true, "data": data}, nil
}

func (s *Server) handleListFiles(ctx context.Context, raw json.RawMessage) (map[string]any, error) {
	items, err := s.listFiles(ctx, raw)
	return wrapData("files", items, err)
}

func (s *Server) handleContextForTask(ctx context.Context, raw json.RawMessage) (map[string]any, error) {
	var req struct {
		Task           string `json:"task"`
		MaxFiles       int    `json:"max_files"`
		MaxSymbols     int    `json:"max_symbols"`
		IncludeTests   *bool  `json:"include_tests"`
		IncludeCallers *bool  `json:"include_callers"`
		MaxTokens      int    `json:"max_tokens"`
		Cursor         string `json:"cursor"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	opts := query.ContextForTaskOptions{
		MaxFiles:       req.MaxFiles,
		MaxSymbols:     req.MaxSymbols,
		IncludeTests:   true,
		IncludeCallers: true,
		MaxTokens:      req.MaxTokens,
		Cursor:         req.Cursor,
	}
	if req.IncludeTests != nil {
		opts.IncludeTests = *req.IncludeTests
	}
	if req.IncludeCallers != nil {
		opts.IncludeCallers = *req.IncludeCallers
	}
	result, err := s.query.ContextForTask(ctx, s.repoID, req.Task, opts)
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "data": result}, nil
}

func (s *Server) handleArchitectureOverview(ctx context.Context, _ json.RawMessage) (map[string]any, error) {
	data, err := s.query.ArchitectureOverview(ctx, s.repoID)
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "data": data}, nil
}

func (s *Server) handleTraceDependencies(ctx context.Context, raw json.RawMessage) (map[string]any, error) {
	var req struct {
		Symbol    string `json:"symbol"`
		Direction string `json:"direction"`
		Depth     int    `json:"depth"`
		Limit     int    `json:"limit"`
		Offset    int    `json:"offset"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	if req.Depth <= 0 {
		req.Depth = 3
	}
	if req.Limit == 0 {
		req.Limit = limits.MaxPage
	}
	result, err := s.query.TraceDependenciesResult(ctx, s.repoID, req.Symbol, req.Direction, req.Depth, req.Limit, max(req.Offset, 0))
	if err != nil {
		return nil, err
	}
	// The chain is paged, so the response says how much of it this is. A bounded
	// page that reported only its own rows would read as a complete traversal.
	return map[string]any{"ok": true, "data": map[string]any{
		"target_found": result.TargetFound,
		"dependencies": result.Dependencies,
		"total":        result.Total,
		"offset":       result.Offset,
		"truncated":    result.Truncated,
	}}, nil
}

func (s *Server) handleDetectFrameworks(ctx context.Context, _ json.RawMessage) (map[string]any, error) {
	imports, err := s.query.AllImports(ctx, s.repoID)
	if err != nil {
		return nil, err
	}
	files, err := s.query.AllFilePaths(ctx, s.repoID)
	if err != nil {
		return nil, err
	}
	detections := framework.Detect(files, imports)
	return map[string]any{"ok": true, "data": map[string]any{"frameworks": detections}}, nil
}

func (s *Server) handleBenchmarkTokens(ctx context.Context, raw json.RawMessage) (map[string]any, error) {
	var req struct {
		Task string `json:"task"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	data, err := s.query.BenchmarkTokens(ctx, s.repoID, req.Task)
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "data": data}, nil
}

func (s *Server) handleCrossLanguageLinks(ctx context.Context, _ json.RawMessage) (map[string]any, error) {
	count, err := s.query.ResolveCrossLanguageLinks(ctx, s.repoID)
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "data": map[string]any{"links_created": count}}, nil
}

func (s *Server) handleSessionLog(ctx context.Context, raw json.RawMessage) (map[string]any, error) {
	var req struct {
		EventType string `json:"event_type"`
		Key       string `json:"key"`
		Value     string `json:"value"`
		Metadata  string `json:"metadata"`
		SessionID string `json:"session_id"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	if err := s.store.SessionLogEvent(ctx, s.repoID, req.SessionID, req.EventType, req.Key, req.Value, req.Metadata); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (s *Server) handleSessionHistory(ctx context.Context, raw json.RawMessage) (map[string]any, error) {
	var req struct {
		SessionID string `json:"session_id"`
		EventType string `json:"event_type"`
		Limit     int    `json:"limit"`
		Offset    int    `json:"offset"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	items, err := s.store.SessionGetHistory(ctx, s.repoID, req.SessionID, req.EventType, req.Limit, req.Offset)
	return wrapData("events", items, err)
}

func (s *Server) handleSessionHotFiles(ctx context.Context, raw json.RawMessage) (map[string]any, error) {
	var req struct {
		SessionID string `json:"session_id"`
		Limit     int    `json:"limit"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	items, err := s.store.SessionGetHotFiles(ctx, s.repoID, req.SessionID, req.Limit)
	return wrapData("hot_files", items, err)
}

func (s *Server) handleSessionContext(ctx context.Context, raw json.RawMessage) (map[string]any, error) {
	var req struct {
		SessionID string `json:"session_id"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	data, err := s.store.SessionGetContext(ctx, s.repoID, req.SessionID)
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "data": data}, nil
}

func (s *Server) handleGraphAnalytics(ctx context.Context, raw json.RawMessage) (map[string]any, error) {
	var req struct {
		Analysis string `json:"analysis"`
		Limit    int    `json:"limit"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	if req.Limit <= 0 {
		req.Limit = 20
	}
	switch req.Analysis {
	case "pagerank":
		items, err := s.query.PageRank(ctx, s.repoID, req.Limit)
		return wrapData("pagerank", items, err)
	case "coupling":
		items, err := s.query.CouplingMetrics(ctx, s.repoID, req.Limit)
		return wrapData("coupling", items, err)
	case "cycles":
		items, err := s.query.DetectCycles(ctx, s.repoID, req.Limit)
		return wrapData("cycles", items, err)
	default:
		return nil, fmt.Errorf("unknown analysis type %q, expected: pagerank, coupling, cycles", req.Analysis)
	}
}

func (s *Server) handleAgenticQuery(ctx context.Context, raw json.RawMessage) (map[string]any, error) {
	var req struct {
		Query    string `json:"query"`
		MaxSteps int    `json:"max_steps"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	llmFn := agent.NewOllamaLLM(s.agentCfg)
	toolFn := func(ctx context.Context, name string, args json.RawMessage) (map[string]any, error) {
		if !agent.AllowedTool(name) {
			return nil, fmt.Errorf("tool %q is not available to agentic_query", name)
		}
		return s.callTool(ctx, name, args)
	}
	ag := agent.New(llmFn, toolFn, req.MaxSteps)
	result, err := ag.Run(ctx, req.Query)
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "data": result}, nil
}

func (s *Server) handleIndex(ctx context.Context, raw json.RawMessage, update bool) (map[string]any, error) {
	var req struct {
		RepoRoot string   `json:"repo_root"`
		RepoPath string   `json:"repo_path"`
		Force    bool     `json:"force"`
		Paths    []string `json:"paths"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	if s.inactive != "" {
		return nil, s.notIndexedError()
	}
	// This server is scoped to one repository, resolved once at startup. A tool
	// argument may assert that repository but may never select another, so no
	// cwd/git fallback resolution runs here: the answer is already s.repoRoot.
	// Refused before config.LoadRepo, UpsertRepo, or BeginScan can touch the
	// requested root.
	if err := s.assertActiveRepoArgs(req.RepoRoot, req.RepoPath); err != nil {
		return nil, err
	}
	if s.store == nil {
		if update || s.open == nil {
			return nil, s.notIndexedError()
		}
		if err := s.initialize(ctx); err != nil {
			return nil, err
		}
	}
	opts := indexer.Options{
		RepoRoot: s.repoRoot,
		Force:    req.Force,
		Paths:    req.Paths,
	}
	var summary store.ScanSummary
	var err error
	if update {
		opts.ScanKind = "update"
		summary, err = s.indexer.Update(ctx, opts)
	} else {
		opts.ScanKind = "index"
		summary, err = s.indexer.Index(ctx, opts)
	}
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "data": summary}, nil
}

func (s *Server) handleCallGraph(ctx context.Context, raw json.RawMessage, callers bool) (map[string]any, error) {
	_, result, err := s.callGraphCards(ctx, raw, callers)
	if err != nil {
		return nil, err
	}
	data := map[string]any{"target_found": result.TargetFound}
	var detailReq struct {
		Detail string `json:"detail"`
	}
	_ = json.Unmarshal(raw, &detailReq)
	level, _ := detail.Parse(detailReq.Detail, defaultToolDetail)
	if callers {
		data["callers"] = s.projector(level).Symbols(ctx, result.Callers)
		if len(result.UnresolvedHints) > 0 {
			data["unresolved_hints"] = s.projector(level).Symbols(ctx, result.UnresolvedHints)
		}
	} else {
		data["callees"] = s.projector(level).Symbols(ctx, result.Callees)
		data["has_more"] = result.HasMore
		if result.NextOffset != nil {
			data["next_offset"] = *result.NextOffset
		}
	}
	return map[string]any{"ok": true, "data": data}, nil
}

// The helpers below answer one tool each and return the tool's typed result.
// They exist so that the JSON envelope above and the compact encoder in
// compact.go are two serializers of one query and one projection: neither
// encoding can drift into a different result set, a different detail level, or a
// different order than the other.

// symbolMatches answers find_symbol (search=false) and search_symbols
// (search=true).
func (s *Server) symbolMatches(ctx context.Context, raw json.RawMessage, search bool) (bool, []detail.Symbol, error) {
	var req struct {
		Query  string `json:"query"`
		Limit  int    `json:"limit"`
		Offset int    `json:"offset"`
		Detail string `json:"detail"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return false, nil, err
	}
	level, err := detail.Parse(req.Detail, defaultToolDetail)
	if err != nil {
		return false, nil, err
	}
	var result store.SymbolSearchResult
	if search {
		result, err = s.query.SearchSymbolsResult(ctx, s.repoID, req.Query, req.Limit, req.Offset)
	} else {
		result, err = s.query.FindSymbolPreferredResult(ctx, s.repoID, req.Query, req.Limit, req.Offset)
	}
	if err != nil {
		return false, nil, err
	}
	return result.Matched, s.projector(level).Symbols(ctx, result.Matches), nil
}

// callGraphCards answers find_callers (callers=true) and find_callees, returning
// the response key alongside the projected page.
func (s *Server) callGraphCards(ctx context.Context, raw json.RawMessage, callers bool) (string, store.NeighborResult, error) {
	var req struct {
		Symbol   string `json:"symbol"`
		SymbolID int64  `json:"symbol_id"`
		Limit    int    `json:"limit"`
		Offset   int    `json:"offset"`
		Detail   string `json:"detail"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return "", store.NeighborResult{}, err
	}
	level, err := detail.Parse(req.Detail, defaultToolDetail)
	if err != nil {
		return "", store.NeighborResult{}, err
	}
	var result store.NeighborResult
	key := "callees"
	if callers {
		key = "callers"
		result, err = s.query.FindCallersResult(ctx, s.repoID, req.Symbol, req.SymbolID, req.Limit, req.Offset)
	} else {
		result, err = s.query.FindCalleesResult(ctx, s.repoID, req.Symbol, req.SymbolID, req.Limit, req.Offset)
	}
	if err != nil {
		return "", store.NeighborResult{}, err
	}
	_ = level
	return key, result, nil
}

// impactRadiusData answers get_impact_radius, returning the traversal result
// with its symbol nodes already projected.
func (s *Server) impactRadiusData(ctx context.Context, raw json.RawMessage) (map[string]any, error) {
	var req struct {
		Symbols []string `json:"symbols"`
		Files   []string `json:"files"`
		Depth   int      `json:"depth"`
		Detail  string   `json:"detail"`
		Limit   int      `json:"limit"`
		Offset  int      `json:"offset"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	level, err := detail.Parse(req.Detail, defaultToolDetail)
	if err != nil {
		return nil, err
	}
	// An omitted limit keeps the established shape as far as the ceiling allows:
	// the impact set is a document about one change, not a browsing page, so
	// its default is the maximum rather than DefaultPage.
	if req.Limit == 0 {
		req.Limit = limits.MaxPageForDetail(string(level))
	}
	data, err := s.query.ImpactRadius(ctx, s.repoID, req.Symbols, req.Files, req.Depth, req.Limit, req.Offset)
	if err != nil {
		return nil, err
	}
	return s.projectImpact(ctx, level, data), nil
}

// relatedTests answers find_related_tests.
func (s *Server) relatedTests(ctx context.Context, raw json.RawMessage) (any, error) {
	var req struct {
		Symbol string   `json:"symbol"`
		File   string   `json:"file"`
		Files  []string `json:"files"`
		Limit  int      `json:"limit"`
		Offset int      `json:"offset"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	// If multiple files provided, aggregate tests from all of them.
	if len(req.Files) > 0 {
		return s.query.RelatedTestsForFilesResult(ctx, s.repoID, req.Files, req.Limit, req.Offset)
	}
	return s.query.RelatedTestsResult(ctx, s.repoID, req.Symbol, req.File, req.Limit, req.Offset)
}

// deadCode answers find_dead_code.
func (s *Server) deadCode(ctx context.Context, raw json.RawMessage) (store.DeadCodeResult, error) {
	req, err := decodePageRequest(raw)
	if err != nil {
		return store.DeadCodeResult{}, err
	}
	return s.query.FindDeadCodeResult(ctx, s.repoID, req.Limit, req.Offset)
}

// listFiles answers list_files.
func (s *Server) listFiles(ctx context.Context, raw json.RawMessage) ([]map[string]any, error) {
	var req struct {
		PathFilter string `json:"path_filter"`
		Limit      int    `json:"limit"`
		Offset     int    `json:"offset"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	return s.query.ListFiles(ctx, s.repoID, req.PathFilter, req.Limit, req.Offset)
}

// traceDependencies answers trace_dependencies, including its depth clamp.
func (s *Server) traceDependencies(ctx context.Context, raw json.RawMessage) ([]map[string]any, int, int, error) {
	var req struct {
		Symbol    string `json:"symbol"`
		Direction string `json:"direction"`
		Depth     int    `json:"depth"`
		Limit     int    `json:"limit"`
		Offset    int    `json:"offset"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, 0, 0, err
	}
	if req.Depth <= 0 {
		req.Depth = 3
	}
	// Depth above the maximum is rejected by validateToolArguments; the store
	// keeps its own backstop. Neither clamps silently on the public path.
	//
	// An omitted limit yields the largest legal page rather than DefaultPage,
	// so an existing caller's chain is unchanged as far as the ceiling allows.
	if req.Limit == 0 {
		req.Limit = limits.MaxPage
	}
	offset := max(req.Offset, 0)
	result, err := s.query.TraceDependenciesResult(ctx, s.repoID, req.Symbol, req.Direction, req.Depth, req.Limit, offset)
	if err != nil {
		return nil, 0, 0, err
	}
	// Report the offset the page actually starts at, which is what
	// get_impact_radius reports too. An offset past the end of the chain would
	// otherwise be echoed back as though rows had been skipped there.
	return result.Dependencies, result.Total, result.Offset, nil
}

// projector builds the response-scoped renderer for one tool call. s.repoRoot is
// the only filesystem root any rendered source can come from -- no tool argument
// contributes a path.
func (s *Server) projector(level detail.Level) *detail.Projector {
	adapter := storeProjection{store: s.store, repoID: s.repoID}
	return detail.NewProjector(level, s.repoRoot, adapter, adapter)
}

// storeProjection adapts the store to the two narrow contracts the rendering
// layer needs. It lives here rather than on the store so that persistence does
// not import presentation, and it binds the repository id once so the renderer
// never has to carry one.
type storeProjection struct {
	store  *store.Store
	repoID int64
}

func (a storeProjection) SymbolMembers(ctx context.Context, refs []detail.MemberRef) (map[int64][]graph.Symbol, error) {
	ranges := make([]store.MemberRange, 0, len(refs))
	for _, ref := range refs {
		ranges = append(ranges, store.MemberRange{
			SymbolID:  ref.SymbolID,
			FileID:    ref.FileID,
			StartLine: ref.StartLine,
			EndLine:   ref.EndLine,
		})
	}
	return a.store.SymbolMembers(ctx, a.repoID, ranges)
}

func (a storeProjection) FileStates(ctx context.Context, paths []string) (map[string]detail.FileState, error) {
	states, err := a.store.FileSourceStates(ctx, a.repoID, paths)
	if err != nil {
		return nil, err
	}
	out := make(map[string]detail.FileState, len(states))
	for path, state := range states {
		out[path] = detail.FileState{
			SizeBytes:     state.SizeBytes,
			MtimeUnixNs:   state.MtimeUnixNs,
			ContentSHA256: state.ContentSHA256,
		}
	}
	return out, nil
}

// projectImpact rewrites an impact-radius result so its symbol nodes carry the
// requested node detail.
//
// The traversal's own output -- the file list and the summary counts -- is
// copied through untouched: node detail says how much of each symbol to show,
// never how much of the graph to report. The input map is not modified, because
// the same map shape is consumed in-process by graph export.
func (s *Server) projectImpact(ctx context.Context, level detail.Level, data map[string]any) map[string]any {
	symbols, ok := data["symbols"].([]graph.Symbol)
	if !ok {
		return data
	}
	out := make(map[string]any, len(data))
	for key, value := range data {
		out[key] = value
	}
	out["symbols"] = s.projector(level).Symbols(ctx, symbols)
	return out
}

// handleAudit runs the production graph audit against the server's active
// repository and returns the same graphaudit.Report the CLI prints. There is
// one audit implementation; this is a second caller of it, not a second copy.
//
// Two differences from the CLI are deliberate:
//
//   - There is no --fail-on equivalent. Exit-code policy is a property of a
//     process, and an MCP tool call has no exit code; a client that wants to
//     gate on severity reads report.status, which is the same value --fail-on
//     consults.
//   - There is no repo argument. Every tool on this server operates on the
//     repository it was started for, and audit follows that convention rather
//     than introducing a way to reach outside it.
//
// The handle is the server's ordinary read-write store, so the driver-level
// guarantee store.OpenReadOnly gives the CLI does not apply here. graphaudit
// issues only SELECT either way -- see its package comment.
func (s *Server) handleAudit(ctx context.Context, raw json.RawMessage) (map[string]any, error) {
	var req struct {
		// Pointer so an omitted `examples` (use the default) is distinguishable
		// from an explicit 0 (counts only).
		Examples *int `json:"examples"`
	}
	if len(raw) > 0 && strings.TrimSpace(string(raw)) != "null" {
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, err
		}
	}
	exampleLimit := graphaudit.DefaultExampleLimit
	if req.Examples != nil {
		if *req.Examples < 0 {
			return nil, fmt.Errorf("invalid examples %d: want 0 or more", *req.Examples)
		}
		// graphaudit spells counts-only as a negative limit and treats 0 as
		// "use the default"; the wire spells counts-only as 0.
		if exampleLimit = *req.Examples; exampleLimit == 0 {
			exampleLimit = -1
		}
	}

	// A lookup failure here means the database itself is unreadable, which the
	// audit below would hit anyway with a less informative message. Surface it
	// rather than reporting an empty canonical path as if the repository simply
	// were not registered.
	repo, found, err := s.store.FindRepo(ctx, s.repoRoot)
	if err != nil {
		return nil, fmt.Errorf("look up repository %s: %w", s.repoRoot, err)
	}
	canonical := ""
	if found {
		canonical = repo.CanonicalPath
	}

	report, err := graphaudit.Run(ctx, s.store, graphaudit.Options{
		RepoID:       s.repoID,
		ExampleLimit: exampleLimit,
		Repository: graphaudit.Repository{
			Root:          s.repoRoot,
			CanonicalPath: canonical,
		},
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "data": report}, nil
}

func (s *Server) handleFileHistory(ctx context.Context, raw json.RawMessage) (map[string]any, error) {
	var req struct {
		Files          []string `json:"files"`
		PathFilter     string   `json:"path_filter"`
		Limit          int      `json:"limit"`
		Offset         int      `json:"offset"`
		IncludeSymbols bool     `json:"include_symbols"`
	}
	if len(raw) > 0 && strings.TrimSpace(string(raw)) != "null" {
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, err
		}
	}
	result, err := s.store.GitHistory(ctx, s.repoID, store.GitHistoryQuery{
		Paths: req.Files, PathPrefix: req.PathFilter, Limit: req.Limit, Offset: req.Offset, Symbols: req.IncludeSymbols,
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "data": result}, nil
}

func wrapData(key string, value any, err error) (map[string]any, error) {
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "data": map[string]any{key: value}}, nil
}

// readFrame reads a single MCP stdio message: one line of JSON terminated
// by '\n' (CRLF tolerated). Empty lines yield an empty payload, which the
// caller skips. EOF is returned when the input is fully consumed.
func readFrame(r *bufio.Reader) ([]byte, error) {
	line, err := r.ReadBytes('\n')
	if err != nil {
		if err == io.EOF && len(line) == 0 {
			return nil, io.EOF
		}
		if err != io.EOF {
			return nil, err
		}
	}
	trimmed := strings.TrimRight(string(line), "\r\n")
	if strings.TrimSpace(trimmed) == "" {
		return nil, nil
	}
	return []byte(trimmed), nil
}

// writeResponse marshals resp as compact JSON and writes it followed by a
// single '\n', per MCP stdio framing.
func writeResponse(w io.Writer, resp rpcResponse) error {
	payload, err := json.Marshal(resp)
	if err != nil {
		return err
	}
	payload = append(payload, '\n')
	_, err = w.Write(payload)
	return err
}

// detailProperty is the JSON Schema for the progressive-disclosure argument.
//
// It is built once and shared by every tool that accepts `detail`, so the four
// level names and the guidance an agent reads cannot drift apart between tools.
// The description is deliberately one line per level: `tools/list` is itself
// part of every session's token budget, and a paragraph per tool would spend
// more than the projection saves.
func detailProperty() map[string]any {
	return map[string]any{
		"type":    "string",
		"enum":    detail.Names(),
		"default": string(defaultToolDetail),
		"description": "How much of each symbol to return. card: identity and location, to choose and drill down. " +
			"skeleton: +signature and members. excerpt: +bounded source. full: +complete source.",
	}
}

// formatProperty is the JSON Schema for the output-encoding argument, shared by
// every tool that accepts `format`.
//
// The description is one line on purpose. tools/list is itself part of every
// session's token budget, and a per-tool copy of the compact grammar would cost
// far more than the encoding saves; the grammar is documented once, in README.
func formatProperty() map[string]any {
	return map[string]any{
		"type":        "string",
		"enum":        compactfmt.Names(),
		"default":     string(defaultToolFormat),
		"description": "Output encoding. compact: v1 tables; compact-v2: typed tables. Both require detail=card.",
	}
}

// defaultToolDetail is the level every migrated MCP tool uses when `detail` is
// omitted. Agents overwhelmingly call these tools to decide where to look next,
// so the cheap representation is the right default and the expensive ones are
// the explicit request.
const defaultToolDetail = detail.Card

// contextMaxTokensProperty and contextCursorProperty document the two
// context_for_task budget arguments. tools/list is itself part of every
// session's token budget, so each is one sentence: what it does, what an agent
// must repeat, and what it may change.
func contextMaxTokensProperty() map[string]any {
	return map[string]any{
		"type":        "integer",
		"default":     query.DefaultContextMaxTokens,
		"description": "Estimated token budget for the response (bytes/4 estimate, not a provider token count). 0 uses the default; over " + strconv.Itoa(query.MaxContextMaxTokens) + " is clamped.",
	}
}

// limitProperty advertises the row ceiling a tool actually enforces, so a
// client can see the bound instead of discovering it by being rejected. The
// two self-bounded tools publish their own maximum; everything else publishes
// the shared card-detail ceiling.
//
// On a tool that also takes `detail`, `maximum` alone would be a half-truth:
// it is exact at the default detail and too high at the richer levels, whose
// rows carry source text. JSON Schema cannot express a bound that depends on
// another property, so the dependency is stated in the description -- and only
// on the tools where it actually applies, rather than charging every tool's
// schema for a caveat that is not true of it.
func limitProperty(tool string, scaledByDetail bool) map[string]any {
	maxRows := limits.MaxPage
	switch tool {
	case "tool_search":
		maxRows = maxToolSearchLimit
	case "usage_stats":
		maxRows = maxUsageToolRows
	}
	prop := map[string]any{"type": "integer", "minimum": 0, "maximum": maxRows}
	if scaledByDetail {
		prop["description"] = "Max " + strconv.Itoa(limits.MaxPageSkeleton) + " at detail=skeleton, " +
			strconv.Itoa(limits.MaxPageSource) + " at excerpt/full."
	}
	return prop
}

func contextCursorProperty() map[string]any {
	return map[string]any{
		"type":        "string",
		"description": "Opaque next_cursor from a previous call, to fetch context that did not fit. Omit for the first page; replay the same task and options, max_tokens may change.",
	}
}

// repoAssertionProperty describes repo_root and repo_path. They may only assert
// this server's active repository; they cannot retarget it. Kept to one line
// because every word here is paid for on every session's tools/list.
func repoAssertionProperty() map[string]any {
	return map[string]any{
		"type":        "string",
		"description": "Optional assertion of the active repository root; any other path is rejected. Cannot retarget this server.",
	}
}

// toolDef renders one tool's advertised definition. The four documented
// properties get their shared schema; everything else is typed by argType, the
// same function the validator consults, so a schema cannot advertise one type and
// the validator enforce another.
func toolDef(name, description string, properties, required []string) map[string]any {
	props := map[string]any{}
	for _, prop := range properties {
		switch prop {
		case "detail":
			props[prop] = detailProperty()
		case "format":
			props[prop] = formatProperty()
		case "max_tokens":
			props[prop] = contextMaxTokensProperty()
		case "cursor":
			props[prop] = contextCursorProperty()
		case "limit":
			props[prop] = limitProperty(name, slices.Contains(properties, "detail"))
		case "offset":
			props[prop] = map[string]any{"type": "integer", "minimum": 0}
		case "depth":
			props[prop] = map[string]any{"type": "integer", "minimum": 0, "maximum": limits.MaxDepth}
		// The rest of the bounded integers. They are published for the same
		// reason limit and depth are: a client that reads the maximum and obeys
		// it must never be rejected, and a bound only the validator knows about
		// can only be found by tripping over it.
		case "max_files", "max_symbols":
			props[prop] = map[string]any{"type": "integer", "minimum": 0, "maximum": limits.MaxContextSelection}
		case "examples":
			props[prop] = map[string]any{"type": "integer", "minimum": 0, "maximum": limits.MaxAuditExamples}
		case "max_steps":
			props[prop] = map[string]any{"type": "integer", "minimum": 0, "maximum": limits.MaxAgentSteps}
		// A server is opened for one repository. These two stay accepted so a
		// client can assert which repository it believes it is addressing, but
		// the schema has to say so: otherwise the only way to discover the rule
		// is to trip over it, and the README is not visible to an MCP client.
		case "repo_root", "repo_path":
			props[prop] = repoAssertionProperty()
		default:
			if argType(prop) == "array" {
				props[prop] = map[string]any{"type": "array", "items": map[string]any{"type": "string"}}
				continue
			}
			props[prop] = map[string]any{"type": argType(prop)}
		}
	}
	schema := map[string]any{
		"type":                 "object",
		"properties":           props,
		"additionalProperties": false,
	}
	if len(required) > 0 {
		schema["required"] = required
	}
	return map[string]any{
		"name":        name,
		"description": description,
		"inputSchema": schema,
	}
}

func decodePageRequest(raw json.RawMessage) (pageRequest, error) {
	var req pageRequest
	if err := json.Unmarshal(raw, &req); err != nil && len(raw) > 0 {
		return pageRequest{}, err
	}
	return req, nil
}

func validateToolArguments(name string, raw json.RawMessage) error {
	spec, ok := toolArgumentSpecs[name]
	if !ok {
		return fmt.Errorf("unknown tool %q", name)
	}
	args := map[string]any{}
	if len(raw) > 0 {
		if strings.TrimSpace(string(raw)) == "null" {
			return fmt.Errorf("arguments must be a JSON object")
		}
		if err := json.Unmarshal(raw, &args); err != nil {
			return fmt.Errorf("invalid arguments payload: %w", err)
		}
	}
	for key := range args {
		expected, ok := spec.properties[key]
		if !ok {
			return fmt.Errorf("unknown argument %q for tool %q", key, name)
		}
		if err := validateArgType(key, args[key], expected); err != nil {
			return err
		}
	}
	for _, req := range spec.required {
		val, ok := args[req]
		if !ok {
			return fmt.Errorf("missing required argument %q", req)
		}
		if s, ok := val.(string); ok && strings.TrimSpace(s) == "" {
			return fmt.Errorf("required argument %q must not be empty", req)
		}
	}
	// `detail` and `format` are the two enum-valued arguments on this surface.
	// Rejecting an unknown value here, rather than falling back to the default,
	// keeps a typo from silently returning a different amount of information, or a
	// different encoding, than the caller asked for.
	level := defaultToolDetail
	if raw, ok := args["detail"]; ok {
		value, _ := raw.(string)
		parsed, err := detail.Parse(value, defaultToolDetail)
		if err != nil {
			return err
		}
		level = parsed
	}
	if raw, ok := args["format"]; ok {
		value, _ := raw.(string)
		format, err := compactfmt.ParseFormat(value, defaultToolFormat)
		if err != nil {
			return err
		}
		// A detail level compact cannot represent is refused before the query runs,
		// so the caller gets one clear error instead of a document that quietly
		// answers a cheaper question than the one asked.
		if format == compactfmt.FormatCompact || format == compactfmt.FormatCompactV2 {
			if err := detail.CompactSupported(level); err != nil {
				return err
			}
		}
	}
	if err := validateArgumentBounds(name, args, level); err != nil {
		return err
	}
	switch name {
	case "find_callers", "find_callees":
		symbol, _ := args["symbol"].(string)
		symbolID, _ := asInt64(args["symbol_id"])
		if strings.TrimSpace(symbol) == "" && symbolID == 0 {
			return fmt.Errorf("one of symbol or symbol_id is required")
		}
	case "find_related_tests":
		symbol, _ := args["symbol"].(string)
		file, _ := args["file"].(string)
		files, _ := args["files"].([]any)
		if strings.TrimSpace(symbol) == "" && strings.TrimSpace(file) == "" && len(files) == 0 {
			return fmt.Errorf("one of symbol, file, or files is required")
		}
	case "get_impact_radius":
		symbols, _ := args["symbols"].([]any)
		files, _ := args["files"].([]any)
		if len(symbols) == 0 && len(files) == 0 {
			return fmt.Errorf("one of symbols or files is required")
		}
	}
	return nil
}

// selfBoundedLimitTools own their `limit` policy and are deliberately not
// routed through the shared one.
//
// `tool_search` caps at 20 and `usage_stats` at 200, and both clamp rather than
// reject. Those are shipped contracts on a discovery tool and on a hidden
// diagnostic; reinterpreting either as an error would change a working API for
// no safety gain, since both are already bounded.
var selfBoundedLimitTools = map[string]bool{
	"tool_search": true,
	"usage_stats": true,
}

// validateArgumentBounds enforces the numeric ranges in internal/limits before
// a tool runs. It is called from validateToolArguments, which is the one gate
// both the direct dispatch and the gateway's tool_call pass through, so a bound
// cannot hold on one surface and not the other.
//
// Rejecting here rather than clamping is the point: a caller that asked for a
// hundred million rows and silently received five hundred has been told
// something false about its own request. Zero keeps its established meaning of
// "use the default"; a negative row count has never had one.
func validateArgumentBounds(name string, args map[string]any, level detail.Level) error {
	intArg := func(key string) (int64, bool) {
		raw, ok := args[key]
		if !ok {
			return 0, false
		}
		// A non-integer was already rejected by validateArgType, including a
		// float too large for int64, so this conversion cannot silently wrap.
		n, ok := asInt64(raw)
		return n, ok
	}

	if n, ok := intArg("limit"); ok && !selfBoundedLimitTools[name] {
		// The ceiling follows the detail level because the row cost does: a
		// page of `full` records carries source text a `card` does not. The
		// encoder chosen by `format` never enters into it.
		maxRows := int64(limits.MaxPageForDetail(string(level)))
		if n < 0 || n > maxRows {
			return fmt.Errorf("argument %q must be between 0 and %d for detail %q (0 uses the tool default)", "limit", maxRows, level)
		}
	}
	if n, ok := intArg("offset"); ok && n < 0 {
		return fmt.Errorf("argument %q must be 0 or more", "offset")
	}
	if n, ok := intArg("depth"); ok && (n < 0 || n > int64(limits.MaxDepth)) {
		return fmt.Errorf("argument %q must be between 0 and %d (0 uses the tool default)", "depth", limits.MaxDepth)
	}
	// max_files and max_symbols widen the candidate set context_for_task ranks.
	// Only the upper bound is added here: their 0-means-default and
	// negative-means-default behavior is part of the compatibility contract, and
	// the cursor fingerprint depends on it.
	for _, key := range []string{"max_files", "max_symbols"} {
		if n, ok := intArg(key); ok && n > int64(limits.MaxContextSelection) {
			return fmt.Errorf("argument %q must be at most %d", key, limits.MaxContextSelection)
		}
	}
	// examples keeps its own zero (counts only) and negative (error) semantics
	// in the audit handler; this only stops the value from multiplying every
	// finding's example queries without bound.
	if n, ok := intArg("examples"); ok && n > int64(limits.MaxAuditExamples) {
		return fmt.Errorf("argument %q must be at most %d", "examples", limits.MaxAuditExamples)
	}
	// Each agent step is a model call plus tool calls, so this bounds time and
	// spend rather than response size.
	if n, ok := intArg("max_steps"); ok && (n < 0 || n > int64(limits.MaxAgentSteps)) {
		return fmt.Errorf("argument %q must be between 0 and %d", "max_steps", limits.MaxAgentSteps)
	}
	// symbols and files cost one lookup per element. `paths` on the indexing
	// tools is deliberately absent: indexing is repository-scale by definition.
	for _, key := range []string{"symbols", "files"} {
		if items, ok := args[key].([]any); ok && len(items) > limits.MaxBatchItems {
			return fmt.Errorf("argument %q must have at most %d items, got %d", key, limits.MaxBatchItems, len(items))
		}
	}
	return nil
}

func validateArgType(name string, value any, expected string) error {
	switch expected {
	case "string":
		if _, ok := value.(string); !ok {
			return fmt.Errorf("argument %q must be a string", name)
		}
	case "boolean":
		if _, ok := value.(bool); !ok {
			return fmt.Errorf("argument %q must be a boolean", name)
		}
	case "integer":
		if _, ok := asInt64(value); !ok {
			return fmt.Errorf("argument %q must be an integer", name)
		}
	case "array":
		if _, ok := value.([]any); !ok {
			return fmt.Errorf("argument %q must be an array", name)
		}
	case "object":
		if _, ok := value.(map[string]any); !ok {
			return fmt.Errorf("argument %q must be an object", name)
		}
	}
	return nil
}

func asInt64(value any) (int64, bool) {
	switch v := value.(type) {
	case float64:
		if float64(int64(v)) == v {
			return int64(v), true
		}
		return 0, false
	case int64:
		return v, true
	case int:
		return int64(v), true
	default:
		return 0, false
	}
}

// handleExplainEdge explains the selected edges from the current graph state
// and returns the same document `codegraph explain` prints as `data`. A
// selector that matches no edge is an error.
func (s *Server) handleExplainEdge(ctx context.Context, raw json.RawMessage) (map[string]any, error) {
	var req struct {
		EdgeID int64  `json:"edge_id"`
		File   string `json:"file"`
		Line   int    `json:"line"`
		Name   string `json:"name"`
		Limit  int    `json:"limit"`
		Offset int    `json:"offset"`
	}
	if len(raw) > 0 && strings.TrimSpace(string(raw)) != "null" {
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, err
		}
	}
	res, err := s.store.ExplainEdges(ctx, s.repoID, store.EdgeSelector{
		EdgeID: req.EdgeID, File: req.File, Line: req.Line, Name: req.Name, Limit: req.Limit, Offset: req.Offset,
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "data": res}, nil
}

func (s *Server) handleDiff(ctx context.Context, raw json.RawMessage) (map[string]any, error) {
	var req struct {
		Base   string `json:"base"`
		Head   string `json:"head"`
		Limit  int    `json:"limit"`
		Offset int    `json:"offset"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	if s.indexer == nil {
		return nil, fmt.Errorf("diff requires the active parser registry")
	}
	res, err := diff.CompareCommits(ctx, s.repoRoot, req.Base, req.Head, s.indexer.Registry(), req.Offset, req.Limit)
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "data": res}, nil
}

// handleSafeToEdit assesses one exact symbol or file and returns the same
// result the CLI prints as `data`. Unknown assessments are data; invalid
// arguments, a missing or ambiguous target, an unindexed repository and I/O
// or SQL failures are tool errors. Like check_constraints it issues reads only.
func (s *Server) handleSafeToEdit(ctx context.Context, raw json.RawMessage) (map[string]any, error) {
	var req struct {
		Symbol   string `json:"symbol"`
		SymbolID int64  `json:"symbol_id"`
		File     string `json:"file"`
	}
	if len(raw) > 0 && strings.TrimSpace(string(raw)) != "null" {
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, err
		}
	}
	res, err := editsafety.Assess(ctx, s.store, s.repoID, editsafety.Options{
		RepoRoot: s.repoRoot, Symbol: req.Symbol, SymbolID: req.SymbolID, File: req.File,
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "data": res}, nil
}

// handleCheckConstraints evaluates the repo-root constraints document against
// the server's repository and returns the same result the CLI prints as `data`.
//
// It takes no config path: a tool call must not be able to make the server read
// an arbitrary file. Statuses such as not_configured or violations are data,
// not tool errors; only invalid arguments and I/O or SQL failures are errors.
// The handle is the server's read-write store, so read-only rests on the
// evaluator issuing SELECT only, which the no-write test pins.
func (s *Server) handleCheckConstraints(ctx context.Context, raw json.RawMessage) (map[string]any, error) {
	var req struct {
		Limit           int  `json:"limit"`
		Offset          int  `json:"offset"`
		StrictFreshness bool `json:"strict_freshness"`
	}
	if len(raw) > 0 && strings.TrimSpace(string(raw)) != "null" {
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, err
		}
	}
	res, err := constraints.Check(ctx, constraints.Options{
		RepoRoot:        s.repoRoot,
		Limit:           req.Limit,
		Offset:          req.Offset,
		StrictFreshness: req.StrictFreshness,
	}, func(context.Context) (*store.Store, int64, error) {
		return s.store, s.repoID, nil
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "data": res}, nil
}
