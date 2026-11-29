# MCP resources (CG-21 Phase A)

CodeGraph exposes read-only MCP resources in schema `codegraph.resource/v1`.
The URI is scoped to the server's indexed repository ID; a server never reads
another repository or treats URI text as a filesystem path.

| URI | JSON document |
| --- | --- |
| `codegraph://repository/<repo-id>/metadata` | `{schema, data}` where `data` contains `repository_id`, `indexed`, and persisted language file counts |
| `codegraph://repository/<repo-id>/freshness` | `{schema, data}` where `data` is the exact `graph.Freshness` document used by `graph_stats`, including explicit degraded/recovering watcher state |
| `codegraph://repository/<repo-id>/capabilities` | `{schema, data}` where `data` is the exact persisted `GraphCapability` document used by capability reporting |

The server implements `resources/list` and `resources/read`. Resource
subscriptions, `resources/subscribe`, `resources/unsubscribe`, and resource
list-change notifications are intentionally unsupported. Initialization
advertises `resources` with no subscription or list-change flags. No resource
read starts a watcher, scans, updates the graph, migrates the database, starts
polling, or performs a network request.

Reads are snapshots of the existing store and watcher evidence. A successful
read does not imply freshness: `freshness.state`, `verdict`, `reasons`,
`live_watcher`, and recovery/liveness fields remain authoritative. Unindexed,
unavailable, malformed, escaped, and unknown URIs return explicit JSON-RPC
errors. Existing tools and the negotiated `2024-11-05` protocol behavior are
unchanged.

Phase A does not claim subscription or push compatibility. Client support must
be verified independently before any Phase B notification design.
