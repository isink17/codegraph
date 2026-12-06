# CodeGraph detailed reference

The full reference for CodeGraph: installation details, client configuration, languages and their limits, the MCP tool surface and its contracts, the database, the CLI, configuration and architecture. The [README](../README.md) is the short overview.

## Contents

**Setup:** [Install](#install) · [First run](#first-run) · [AI client configuration](#ai-client-configuration) · [Supported languages](#supported-languages) · [Agent Skill](#agent-skill)

**Reference:** [MCP Tools](#mcp-tools-32) · [Index and database behavior](#index-and-database-behavior) · [Database compatibility](#database-compatibility) · [Result Limits](#result-limits) · [Usage / Token Meter](#usage--token-meter) · [CLI Reference](#cli-reference) · [Optional: Embeddings & Agentic Mode](#optional-embeddings--agentic-mode) · [Configuration](#configuration) · [Architecture](#architecture) · [Building from Source](#building-from-source) · [Known limitations and scope of 2.0](#known-limitations-and-scope-of-20) · [Further documentation](#further-documentation) · [License](#license)

For the MCP resource surface (CG-21 Phase A), see [MCP resources](mcp-resources.md).

For the optional single-class Kotlin/JVM binary signature diagnostic, see
[JVM Binary Signature Inspector](jvm-binary-inspector.md).

## Install

### With the installer scripts

Once v2.0.0 is released, `install.sh` (macOS, Linux) and `install.ps1` (Windows) at the repository root install the native binary for the current machine:

~~~bash
sh install.sh v2.0.0              # omit the version to install the latest release
sh install.sh --uninstall
~~~

~~~powershell
.\install.ps1 -Version v2.0.0
.\install.ps1 -Uninstall
~~~

Piped from `curl` or `irm`, pass arguments as `sh -s -- v2.0.0` or set `CODEGRAPH_VERSION`. Environment overrides: `CODEGRAPH_VERSION` (release tag, `vX.Y.Z`), `CODEGRAPH_INSTALL_DIR` (default `~/.local/bin`, or `%LOCALAPPDATA%\Programs\CodeGraph` on Windows) and `CODEGRAPH_RELEASE_BASE_URL` (default `https://github.com/isink17/codegraph/releases/download`).

Each run downloads `codegraph-<version>-<os>_<arch>` (`.exe` on Windows) and its `.sha256` sidecar into a staging file inside the install directory, refuses to continue unless the SHA-256 matches and the staged binary's `--version` prints `codegraph <version>`, and only then renames it over the installed binary. On Windows a running `codegraph.exe` (for example an MCP server) is renamed aside first and the leftover is removed on the next run. Neither script edits `PATH` or shell profiles: they print a hint when the install directory is not on `PATH` and a warning when another `codegraph` (an older `go install` or npm copy) comes first on `PATH`.

Platforms: Linux and macOS on x86_64 and arm64, Windows on x64 and ARM64. An x86_64 shell under Rosetta 2 gets the native `darwin_arm64` build, and Windows uses the OS architecture, so x64 PowerShell on an ARM64 machine gets `windows_arm64`. Linux with musl libc (Alpine) is refused because release binaries are glibc CGO builds; 32-bit systems and other operating systems are refused with an explicit error. MSYS2, Git Bash and Cygwin are pointed to `install.ps1`. On those platforms, build from source.

Offline install: copy the asset and its sidecar into `DIR/vX.Y.Z/`, then run `CODEGRAPH_RELEASE_BASE_URL=file:///absolute/DIR sh install.sh vX.Y.Z`, or on Windows set `$env:CODEGRAPH_RELEASE_BASE_URL = 'file:///C:/absolute/DIR'` before `.\install.ps1 -Version vX.Y.Z`.

Upgrade by re-running the installer with the new version (or no version for the latest): it uses the same checksum and version checks. v2.0 has no `codegraph upgrade` command, and `go install ...@latest` does not reach v2 releases because the module path has no `/v2` suffix. `--uninstall` / `-Uninstall` removes only the `codegraph` binary in the install directory; repository `.codegraph` indexes, configuration and MCP client entries written by `codegraph install` stay.

Recovery: a failed or interrupted run leaves the previously installed binary untouched and removes its staging files, so re-run the installer once the cause (network, disk space, a bad release asset) is fixed. If a Windows upgrade cannot move the new binary in, the previous `codegraph.exe` is moved back and the error says so.

### From a release archive

Once v2.0.0 is released, [GitHub Releases](https://github.com/isink17/codegraph/releases) will provide native archives with SHA-256 sidecar files for `darwin_amd64`, `darwin_arm64`, `linux_amd64`, `linux_arm64`, `windows_amd64` and `windows_arm64`. Windows archives are ZIP files; the others are tar.gz. Each release also carries the raw binaries with their own sidecars. Release binaries are native CGO builds.

Verify an archive against its adjacent `.sha256` file before extracting it and placing the binary on `PATH`: compare the digest in the sidecar with `shasum -a 256 <archive>` on macOS, `sha256sum <archive>` on Linux, or `(Get-FileHash <archive> -Algorithm SHA256).Hash` in PowerShell.

Until then, the latest published release is v1.2.0, which predates v2 and has none of its capabilities.

### From source

~~~bash
git clone --depth 1 --branch v2.0 https://github.com/isink17/codegraph.git
cd codegraph
go install ./cmd/codegraph
~~~

This requires Go 1.26.0 or newer and a C compiler for the tree-sitter CGO bindings. The Go bin directory must be on `PATH`. A `CGO_ENABLED=0` build works but has reduced graph capability; see [Supported languages](#supported-languages).

## First run

From the repository you want to work on:

~~~bash
codegraph install
codegraph index .
codegraph doctor
~~~

`codegraph install` creates local defaults and attempts to add CodeGraph to supported clients with existing config files; it leaves existing CodeGraph entries untouched. Restart the client after configuration. `codegraph doctor` reports local setup and graph capability; it is not needed for routine indexing.

Normal commands may check GitHub Releases once per 24 hours. Set `DO_NOT_TRACK` or `CODEGRAPH_NO_UPDATE_CHECK` to a non-empty value other than `0` or `false` to disable that check and prevent creation or update of the local version-check state file.

## AI client configuration

`codegraph install` auto-configures Claude Code, Cursor, Windsurf, and Gemini CLI when their config files exist. Codex and other MCP clients need manual configuration; `install` prints snippets but does not edit Codex config. A common JSON client entry is:

~~~json
{
  "mcpServers": {
    "codegraph": {
      "command": "codegraph",
      "args": ["serve"]
    }
  }
}
~~~

Without `--repo-root`, `serve` adopts the git toplevel of the client's working directory only when it is already indexed; add `"--repo-root", "<path>"` to `args` to pin a repository. See [Repository state](#repository-state).

For Codex, use the printed TOML snippet in its MCP configuration:

~~~toml
[mcp_servers.codegraph]
command = "codegraph"
args = ["serve"]
startup_timeout_sec = 60
~~~

More examples are in [`examples/`](../examples/README.md). The default full mode advertises 32 tools; gateway mode advertises four core tools plus `tool_search` and `tool_call` (see [Gateway MCP mode](#gateway-mcp-mode---tool-mode)).

## Supported languages

Native CGO builds register 18 user-facing language categories through 27 native adapters; JavaScript and TypeScript share the `typescript` adapter. The category count is a public grouping, not a count of registered parser implementations.

| Language | Extensions |
|---|---|
| Go | `.go` |
| Python | `.py`, `.pyw` |
| TypeScript | `.ts`, `.tsx`, `.mts`, `.cts` |
| JavaScript | `.js`, `.jsx`, `.mjs`, `.cjs` |
| Java | `.java` |
| Kotlin | `.kt`, `.kts` |
| Dart | `.dart` |
| Lua | `.lua` |
| HCL / Terraform | `.tf`, `.tofu`, `.tfvars`, `.hcl` |
| Rust | `.rs` |
| Scala | `.scala` |
| C# | `.cs` |
| Ruby | `.rb`, `.rake` |
| Swift | `.swift` |
| PHP | `.php`, `.module`, `.install`, `.theme` |
| C / C++ (including Metal and CUDA) | `.c`, `.h`, `.cpp`, `.hpp`, `.cc`, `.cxx`, `.hh`, `.hxx`, `.ipp`, `.metal`, `.cu`, `.cuh` |
| Solidity (CGO only) | `.sol` |
| Svelte (CGO only) | `.svelte` |

The following registered adapters are intentionally not separate public
semantic categories: they provide bounded syntax/reference extraction and do
not claim general call-edge resolution: Bash (`.sh`, `.bash`), Luau (`.luau`),
Vue (`.vue`), Astro (`.astro`), R (`.r`, `.R`), Objective-C (`.m`, `.mm`),
Pascal (`.pas`, `.dpr`, `.dpk`, `.lpr`), COBOL (`.cob`, `.cbl`, `.cpy`), CFML
(`.cfm`, `.cfml`, `.cfc`, `.cfhtml`, `.cfscript`), and VB.NET (`.vb`, `.bas`,
`.cls`). Metal and CUDA are already included in the C/C++ category. These
adapters are CGO-only and are unavailable in explicit no-CGO builds.

The table describes native CGO adapter routing. Without CGO, the heuristic
fallbacks also recognize JavaScript `.cjs` and Python `.pyw`; `.mts`/`.cts`,
`.rake`, and the Drupal PHP suffixes remain CGO-only. The registry reports the
extensions actually available in each build.

For HCL, "call edges" in capability and `doctor` output means Terraform `references` edges; Terraform has no calls.

Explicit `CGO_ENABLED=0` builds are not equivalent: Go and Python retain call edges, while the other languages provide heuristic symbol/import navigation without call edges. Solidity and Svelte are unavailable without CGO. Symbols, imports, and search are incomplete in those fallback parsers. Python's fallback also misses some call sites. Relationship queries and `codegraph doctor` report graph capability.

All call resolution uses partial static models, not language runtimes. Solidity extracts supported declarations and records imports, modifier invocations, and grammar `call_expression` syntax as unbound references; it emits no call edges or generic file-import rows. It does not resolve calls, imports, inheritance, overloads, library dispatch, modifier execution, or dynamic dispatch. See [Solidity parser provenance and validation](solidity-lp2-validation.md). Svelte reads only the leading instance and module `<script>` blocks (JavaScript, or `lang="ts"`) and extracts their declarations, literal imports and call references through the TypeScript/JavaScript parser; templates, directives and styles contribute nothing, and no call edges are resolved. See [Svelte component parsing](svelte-parser-provenance.md). Metal (`.metal`) and CUDA (`.cu`, `.cuh`) files are C++ to the C/C++ adapter: CGO builds blank Metal `[[...]]` attributes, CUDA execution-space specifiers, `__launch_bounds__(...)` and `<<<...>>>` launch configurations before parsing, so a kernel launch is an ordinary call; a `.h` or `.hpp` header gets this only when it contains `__global__`, `__device__` or `<<<`. Lua extracts declarations, literal `require` imports, and call references, and resolves only a bare call whose innermost lexical binding is a never-reassigned `local function` of the same file; globals, fields, methods, modules, and any file with a parse error or whose own code can reach the `debug` library (a free `debug`, `_G`/`_ENV` or loader reference, or a computed module name or global-table key) stay unresolved, and every Lua call stays unresolved while any indexed Lua file can reach it (CGO builds only). Scala (V1) extracts packages, imports with renames and wildcards, classes, objects, traits, enums, defs, vals, type aliases, givens and extension methods, plus call references; CGO builds also record local defs and resolve only a bare call that Scala's scoping provably binds to a local def of the same file (no other spelling of the name, no import, and no type, template or given in between); every other call stays unresolved, because implicit/given scope, extension methods, inheritance and overloads decide what a Scala call runs. Terraform/OpenTofu (`.tf`, `.tfvars`) records providers, resources, data sources, variables, locals, outputs and module calls under their Terraform addresses (`aws_instance.web`, `data.aws_ami.base`, `var.region`, `local.tags`, `module.vpc`) and `var.`/`local.`/`module.`/`data.`/resource traversals as `references` edges, never calls; a reference binds only to the single declaration of its address in the same directory (module), and duplicates, missing declarations, splats, non-literal indexes, cross-module addresses and any directory holding an unparsable `.tf` file stay unresolved. Module `source` strings are recorded as written and never fetched. Terraform names are short, so query by address (`var.region`, not `region`). Other `.hcl` files (Packer, Nomad, Terragrunt) get only top-level blocks and attributes. CodeGraph does not evaluate Terraform plans or expressions. Dart (V1) extracts directives, classes, mixins, extensions, extension types, enums, typedefs, functions, members, constructors and call references; CGO builds resolve only a bare call that lexical scoping binds to a local function or, in a library without `part` files, a top-level function of the same file, and every qualified, cascade, constructor, extension, imported or shadowable call stays unresolved, because extension methods, cascades, mixins and package resolution decide what a Dart call runs. Node.js repositories are supported, but full tree-sitter node support is still in progress. Python models only selected source-visible mutation forms; Ruby does not infer runtime load order or Rails/Zeitwerk mappings. C# may leave `using static` calls unresolved when inheritance or enclosing members could change the target. See [language scope models](scope-models.md), [Lua grammar provenance](lua-grammar-provenance.md), [Scala grammar provenance](scala-grammar-provenance.md), [HCL grammar provenance](hcl-grammar-provenance.md), [Dart grammar provenance](dart-grammar-provenance.md), and [Ruby scope and limitations](ruby-scope.md).

## Agent Skill

[skills/codegraph](../skills/codegraph/SKILL.md) teaches coding agents to start with focused graph context, drill into source, and use callers, callees, and impact queries. Install it with the [Skills CLI](https://github.com/vercel-labs/skills):

~~~bash
npx skills add isink17/codegraph --skill codegraph
~~~

This installs the Agent Skill from the repository, not the CodeGraph binary. The skill supports clients that accept Agent Skills and documents both MCP modes and the CLI fallback.

## MCP Tools (32)

**Tool categories:** [Code Intelligence](#code-intelligence) · [Architecture & Analysis](#architecture--analysis) · [Repository Management](#repository-management) · [Session Memory](#session-memory) · [Agentic](#agentic)

**Details:** [Tools not listed in `tools/list`](#tools-not-listed-in-toolslist) · [Progressive disclosure (`detail`)](#progressive-disclosure-detail) · [Compact output (`format`)](#compact-output-format) · [Query contract](#query-contract) · [Graph capability and `limitations`](#graph-capability-and-limitations) · [Token budget and continuation (`context_for_task`)](#token-budget-and-continuation-context_for_task) · [Gateway MCP mode (`--tool-mode`)](#gateway-mcp-mode---tool-mode)

### Code Intelligence

| Tool | Description |
|---|---|
| `find_symbol` | Find symbols by exact or substring query |
| `search_symbols` | Search symbol names, signatures, and docs (FTS5) |
| `search_semantic` | Hybrid semantic search (vector + FTS when embeddings enabled) |
| `find_callers` | Find resolved callers of an indexed symbol |
| `find_callees` | Find resolved callees of an indexed symbol |
| `get_impact_radius` | Estimate resolved dependency impact and report uncertainty |
| `trace_dependencies` | Trace resolved dependency edges from an exact symbol |
| `find_related_tests` | Find likely related tests for a symbol, file, or changed files |
| `find_dead_code` | Find symbols with no callers or references |
| `context_for_task` | Build a focused, token-budgeted context bundle for a natural-language task |

### Architecture & Analysis

| Tool | Description |
|---|---|
| `architecture_overview` | Language breakdown, directories, entry points, hub symbols |
| `graph_analytics` | PageRank, coupling metrics, or cycle detection |
| `detect_frameworks` | Detect frameworks and libraries used in the repo |
| `cross_language_links` | Find and create cross-language symbol references |
| `benchmark_tokens` | Estimate token savings vs. reading raw files |
| `diff` | Compare two local commits as deterministic semantic graph changes (files, declarations, edges, test links), with rename annotations and an evidence-backed change-risk assessment (`diff.risk`, see `docs/change-risk.md`) |

### Repository Management

| Tool | Description |
|---|---|
| `index_repo` | Index a repository into the local code graph |
| `update_graph` | Update only changed files |
| `list_files` | List indexed files with optional path filter |
| `graph_stats` | Repository graph statistics, plus a read-only `freshness` status (never "fresh"; see [freshness](freshness.md)) |
| `supported_languages` | List supported languages and extensions |
| `list_repos` | List known repositories |
| `list_scans` | List recent scans |
| `latest_scan_errors` | List indexer errors from the last scan |
| `audit` | Audit the indexed graph for integrity, resolver-correctness, and trust issues (read-only). Optional `examples` integer caps examples per finding; `0` means counts only |
| `check_constraints` | Check architectural dependency rules between path groups declared in the repo-root `.codegraph-constraints.json` (read-only). `limit`/`offset` page the findings; `strict_freshness` adds a coverage verdict; see [constraints](constraints.md) |
| `safe_to_edit` | Assess editing one exact symbol (`symbol` qualified name or `symbol_id`) or `file` under named static rules: `status` `assessed`/`unknown`, `verdict` `CAUTION`/`UNSAFE` (SAFE is never produced in v1), with rules, evidence, freshness and coverage (read-only); see [safe to edit](safe-to-edit.md) |

### Session Memory

| Tool | Description |
|---|---|
| `session_log` | Log a session event (read, edit, decision, task, fact) |
| `session_history` | Get session event history |
| `session_hot_files` | Get most frequently accessed files |
| `session_context` | Get aggregated session context for pre-loading |

### Agentic

| Tool | Description |
|---|---|
| `agentic_query` | Ask a question answered by a local AI agent that reasons over the code graph (requires Ollama) |

### Tools not listed in `tools/list`

`file_history`, `explain_edge`, and `usage_stats` are callable by exact name but are not advertised in either tool mode. Gateway clients can find them with `tool_search`; full-mode clients need to call the documented name directly. See [file history](git-history.md), [edge explanations](explain.md), and [usage / token meter](#usage--token-meter).

### Progressive disclosure (`detail`)

`find_symbol`, `search_symbols`, `find_callers`, `find_callees`, and
`get_impact_radius` accept an optional `detail` argument. It controls how much of
each symbol comes back, and nothing else -- traversal results still report the
same symbols, files, and counts at every level.

| `detail` | What each symbol carries | Use it to |
|---|---|---|
| `card` (default) | name, qualified name, kind, language, file, line, symbol id, stable key | choose between candidates and drill down |
| `skeleton` | + signature, visibility, container, doc summary, end line, member declarations | inspect an API or a type's shape |
| `excerpt` | + source around the symbol: a few lines of context, capped tightly, marked `truncated` when the symbol is longer | read the implementation around a target |
| `full` | + a large bounded source window that contains what `excerpt` returned, plus `range` and `file_id` | inspect the richest projection |

`detail=full` returns every field these tools returned before progressive
disclosure existed, under the same name and with the same value, so nothing became
unreachable. Its source is a large bounded window; truncation is explicit. The one
difference: a field whose value is empty is omitted rather than sent as `""` or
`0`, which is what every other level does too. Use a card's `qualified_name` as a
`find_symbol` query. Where relationship tools accept `symbol_id`, prefer that exact
identity; `stable_key` is metadata, not a universal selector.

Source is read from disk only for `excerpt` and `full`, and only for the symbols
actually being returned; `card` and `skeleton` touch no files. Rendered source is
always LF-joined and confined to the repository root, and the file is compared
against what the indexer recorded, so source read from a file that changed after
indexing comes with a `source_note` saying so rather than silently misattributed.

Everything that thins a response says so. `truncated` marks source cut by a line
ceiling or clamped to a file that has since shrunk and reports the real range in
`available_start_line`/`available_end_line`; `member_count` appears when a
skeleton's member list was capped; and `skeleton_note` / `source_note` explain
every other case -- a container whose members were not looked up, a symbol whose
source was omitted, a parser that recorded no body range, a file that changed
since indexing. Results are still bounded pages: one response looks up members
for a bounded number of containers and renders source for a bounded number of
symbols; the rest carry the matching note. Both bounds sit well above any paged
request, so a `limit` you asked for is always honoured in full.

The tools that still return the pre-projection symbol shape -- `search_semantic`,
`find_dead_code`, `trace_dependencies`, `find_related_tests`, and
`context_for_task` -- are unchanged, because their records are already card-sized
and adding `detail` to them could only make a response larger.

### Compact output (`format`)

`find_symbol`, `search_symbols`, `find_callers`, `find_callees`,
`get_impact_radius`, `find_related_tests`, `find_dead_code`, `list_files`, and
`trace_dependencies` accept an optional `format`:

| `format` | Encoding |
|---|---|
| `json` (default) | the ordinary `{"ok":true,"data":...}` envelope |
| `compact` | the unchanged v1 tabular document |
| `compact-v2` | an opt-in typed table with reversible string-array cells; [exact grammar and bounds](compact-v2.md) |

`format` is optional and defaults to JSON. The JSON form remains the standard
response format, but newer releases may add presence, uncertainty, or pagination
metadata fields; clients should ignore unknown additive fields. `compact` removes
repeated JSON keys and is intended to reduce payload size on bulk card pages; it
only encodes `detail=card`, which is the default.
`detail=skeleton`, `excerpt`, and `full` with `format=compact` are rejected rather
than silently answered with cards: beyond a card the payload is source text and
prose, where the keys are a rounding error. Errors are ordinary MCP tool errors in
either encoding.

A typical loop is discover cheaply, then drill into one symbol:

```
search_symbols(query="resolve", limit=50, format="compact")   # pick a symbol_id
find_symbol(query="<qualified_name>", detail="excerpt")       # read the code
```

`search_semantic` and `graph_analytics` stay JSON-only: their row shapes are not
fixed (a hybrid semantic hit carries a `kind` the fallback does not, and `why` is
a list), so a fixed-column table would have to drop or nest a field.
`context_for_task` stays JSON-only because its `estimated_tokens`/`max_tokens`
contract budgets the exact JSON document it returns; compacting after budgeting
would make the reported estimate describe a payload the caller never received.

**Compatibility.** JSON remains the default. `compact` retains v1 bytes, including
its ambiguous comma-joined presence lists. Select `compact-v2` explicitly for
lossless arrays; it declares `scalar`/`string[]` columns with `@types` under
`@codegraph.compact/v2`. V1 decoders reject v2; use the dedicated typed decoder.
See [compact v2](compact-v2.md) for supported schemas, strict errors and limits.

**compact/v1 grammar.** The format identifier is `codegraph.compact/v1`, and it is
versioned independently of the CodeGraph release version.

```
@codegraph.compact/v1
@tool search_symbols
@section matches
@columns symbol_id→stable_key→name→qualified_name→kind→language→file→line
253→type:audit:CaseResult→CaseResult→audit.CaseResult→type→go→internal/audit/audit.go→158
```

(`→` is a literal tab above.)

- **Lines** are separated by LF on every platform, and the document ends with a
  single LF. Directives begin with `@`; every other line is a row.
- **Fields** are separated by a tab. A row always has exactly as many cells as its
  section has columns, in the order `@columns` gives.
- **Sections** have stable names and a stable order, and each has its own columns.
  `get_impact_radius` emits `symbols`, then `files`, then `summary`, plus seed
  presence metadata, so traversal counts stay separate from symbol rows rather
  than being flattened into them.
- **Escapes**, and nothing else — no trimming, no case folding, no path
  rewriting: `\\` backslash, `\t` tab, `\n` line feed, `\r` carriage return, `\@`
  at sign. Any other `\x` is a decode error. A path is opaque data, so a literal
  backslash in a Windows-style name round-trips as itself.
- **Values.** Text as-is; integers in decimal; floats in the shortest form that
  parses back exactly; booleans as `true`/`false`.
- **Empty and absent.** Columns are fixed, so there is no "key omitted": a field
  JSON drops for being empty is an empty cell, which reads back as the same zero
  value. A section with no rows is still a header, so an empty result is a valid
  document.

`compact` is an MCP encoding. The CLI is unchanged: its only `--format` is
`graph export`'s `json|dot`, which means something else.

### Query contract

Relationship tools report only persisted, resolved edges. Unresolved spellings
are evidence, not confirmed relationships. For `find_callers`, an unknown name
may therefore produce `unresolved_hints` separately from `callers`; those hints
do not identify callers of a known indexed symbol.

When `symbol_id` is accepted, a non-zero value is the authoritative identity in
the current repository. The `symbol` string is used to resolve a target only
when `symbol_id` is not provided; a stale or foreign ID is not rescued by the
string.

Presence is independent of the current page: `matched` on `find_symbol` and `search_symbols` means the query has
at least one match (`search_semantic` does not expose presence metadata), while `target_found` means the requested relationship,
test, or trace target resolved and its result may still be empty. A missing
related-test or trace target is a successful result with `target_found: false`.

`get_impact_radius` returns `seed_presence` with `requested`, `found`, and
`missing`. Its `summary.unresolved_edges` and `summary.unresolved_names` count
unresolved outgoing evidence in the full resolved impact closure; they do not
expand traversal, map names to candidates, or change with page size/offset.

`trace_dependencies` resolves one exact semantic seed and follows resolved
edges only. Exact qualified identities take precedence; ambiguous name lookup fails closed.
Its `total` is the full canonical traversal size before pagination, `offset` is
the effective (clamped) page offset, and `truncated` says whether more canonical
rows remain after the returned page. There is no CLI trace command.

#### Graph capability and `limitations`

Call relationships are only as complete as the parsers that wrote the persisted
graph, which may be a different build from the one answering. Each language's
capability is read from the parser profiles stored per file:

| `graph_capability` | Meaning |
|---|---|
| `call_capable` | Every file was written by one parser profile that emits call edges |
| `symbols_only` | Every file was written by one profile that emits no call edges |
| `unknown_provenance` | Some files predate recorded parser provenance |
| `mixed` | The files were written by more than one profile or capability; at graph level, languages disagree |

`supported_languages` adds `graph_capability` (`state` plus per-language
`graph_capability` and `parser_profiles`) once the repository has a graph.

`find_callers`, `find_callees`, `get_impact_radius`, `trace_dependencies`,
`find_related_tests`, `find_dead_code`, `graph_analytics` and `context_for_task`
(unless `include_callers` is `false`) add a top-level
`limitations` list next to `ok` and `data` when the graph holds a language that is
not fully call-capable:

```json
{"data":{"callers":[],"target_found":true},"limitations":[{"language":"java","graph_capability":"symbols_only","effect":"call edges absent: indexed symbols-only; an empty or short result is not evidence of no relationship"}],"ok":true}
```

The list is repository-wide: a caller, an impact path or a dead-code verdict can
cross languages, so every affected language is listed. A `call_capable` language
is also listed when its profile is the approximate `python-regex` fallback, which
misses some call sites. When every language is call-capable through a complete
parser the field is absent and the response is byte-for-byte unchanged. Compact
responses (`format=compact`) carry the same rows in a `limitations` section, and
the CLI `callers`, `callees`, `impact` and `find_related_tests --json` commands add
the same `limitations` key to their JSON. `find_related_tests` without `--json`
keeps stdout a path list and prints one `limitations:` line to stderr.
`context_for_task`'s `estimated_tokens` covers `data` only, so the list does not
change it. `codegraph doctor` reports the same four states per repository under
`parser.graph_capability`, with a recommendation when the graph is reduced.

`find_dead_code` classifies only languages whose persisted call graph records
callers from every file. Each other indexed language is left out of `dead_code`
and named in `data.skipped_languages` with its `graph_capability` and a `reason`:
`no_call_edges` (symbols-only: Svelte, Solidity, and every language but Go and
Python in a `CGO_ENABLED=0` index), `same_file_calls_only` (Dart, Lua, Scala and Swift,
whose calls bind only to functions of the calling file),
`mixed_parser_profiles` or `unknown_parser_provenance`. A skipped language's file
may still use a symbol of a classified one, so a symbol is also withheld when
any identifier segment of a reference in such a file names it (`Store.create`
withholds `Store` and `create`), or when it is declared in a file such a file
imports. A relative import covers `util.ts` and `util/index.ts`; an alias such
as `$lib/fmt.js` or `@/x`, which needs bundler config to resolve, covers every
file whose path, without its extension, ends in `lib/fmt` or `x`; a module
path such as Scala's `import demo.Widget` covers files ending in `demo/Widget`
and withholds the name `Widget`, and a wildcard `demo._` covers every file in a
directory ending in `demo`; and re-exports from an imported file
(`export * from './more'`) are followed. A withheld name applies to every
classified language, so a Svelte call to `JSON.parse` also withholds a Go
`parse`. Not followed: an alias whose target directory has another name, bare `baseUrl` or
workspace-package specifiers, and a barrel that imports a name and exports it
in a separate statement. The key is absent when no language is skipped. A listed symbol
is a candidate, not proof: exported API, reflection, dynamic dispatch and calls
the resolver left unresolved are not callers in the graph.

Not covered: `architecture_overview` (hub symbols are ranked by call edges),
`cross_language_links` and `agentic_query` answers carry no `limitations`
field; read `supported_languages` for the graph's capability.

### Token budget and continuation (`context_for_task`)

`context_for_task` is the selector at the front of that workflow: it ranks the
context for a task and returns as much of it as a token budget pays for, with the
identity needed to drill into anything it named. Any caller/callee context is
based on resolved relationship edges, not guessed name matches.

| Argument | Meaning |
|---|---|
| `max_tokens` | Budget for the serialized context document. Omitted or `0` uses 4000; negative is an error; anything above 200000 is clamped. |
| `cursor` | Opaque `next_cursor` from a previous call, to fetch the context that did not fit. |

The count is an estimate -- `ceil(bytes / 4)` over the response document itself,
not a model provider's tokenizer. `estimated_tokens` is measured on the exact
document returned, its file envelopes, counters and `next_cursor` included, so a
page never overshoots the budget it advertises. The budget covers that document;
the MCP result wrapper around it (`{"ok":true,"data":...}`) adds a further ~5
estimated tokens.

`max_files` bounds the production files the answer covers; the `test_files`
section is bounded separately, by the tests linked to those files. Candidates are
ranked before they are budgeted: direct semantic matches first, then callers and
callees of those matches, then the tests that cover them. Only the strongest few
matches are expanded through the graph, so a call's cost does not grow with the
number of search hits, and a match the search itself rated near zero can fall
behind a caller of the top match -- a match with real relevance never does. The
order is a total order (score, relevance class, file path, stable identity), so
two calls against the same graph return byte-identical pages and an offset cursor
is safe.

When context is withheld, the response carries `has_more`, `remaining_symbols`,
and `next_cursor`. Replay the same `task` and the same ranking options with the
cursor to continue; `max_tokens` may differ between pages. A cursor is refused --
rather than silently skipping or repeating context -- if the repository, the task,
a ranking option, the indexed generation, or the ranking itself has changed since
it was issued. Start again without a cursor in that case.

Each returned symbol carries `symbol_id`, `stable_key`, and `qualified_name`, and
its `signature`/`doc_summary` are bounded card-sized values. Source is never
embedded: use `qualified_name` with `find_symbol` and, where relationship tools
accept it, prefer exact `symbol_id`; `stable_key` remains metadata. Request
`detail=excerpt` or `detail=full` when you need the code.

The same four levels are available on the CLI as `--detail`. The CLI default is
different on purpose: `codegraph find_symbol` and friends keep printing every
indexed field unless `--detail` is passed, because their JSON has always been
consumed by scripts.

**Language coverage.** `skeleton` members and `full` bodies need the parser to
have recorded a symbol's end line. The tree-sitter parsers (the default `cgo`
build) do; the regex fallback parsers used in `CGO_ENABLED=0` builds record only
the declaration line, as does the pure-Go Python parser. For those, a skeleton
says so in `skeleton_note` instead of listing members, and `full` returns a
bounded window around the declaration with a `source_note` explaining why. Go
built with either registry is unaffected.

### Gateway MCP mode (`--tool-mode`)

Describing 32 tools costs a session 13,941 bytes, or 3,486 estimated tokens
(`ceil(bytes / 4)`), before it asks a single question. Gateway mode is an opt-in
surface that charges a fraction of that without removing anything:

```bash
codegraph serve --tool-mode gateway
codegraph install --tool-mode gateway   # write it into the client config
```

`install` never overwrites a `codegraph` entry a client config already has. If you
are already configured, it prints the `args` to change (`["serve", "--tool-mode",
"gateway"]`) rather than replacing your entry.

| Mode | `tools/list` | Estimated tokens |
|---|---|---|
| `full` (default) | all 32 tools | 3,486 (13,941 bytes) |
| `gateway` | 4 core tools + `tool_search` + `tool_call` | 1,075 (4,300 bytes; about 69% fewer) |

`full` remains the default and advertises all 32 tools. The two gateway tools
appear only in gateway mode.

In gateway mode the tools an ordinary navigation session uses on nearly every task
stay direct — `context_for_task`, `find_symbol`, `find_callers`, `find_callees` —
so the common workflow needs no lookup at all. Everything else is found and called
on demand:

```
tool_search(query="dependency trace")            # -> trace_dependencies
tool_call(name="trace_dependencies",
          arguments={"symbol": "Resolve", "depth": 3})
```

`tool_search` returns card-sized metadata: name, one-line description, category,
whether the tool is already direct, and whether it writes. Results are bounded (5
by default, 20 at most) and deterministic — it is a local name-and-description
search, with no index, embeddings, or network. Add `include_schema` with an exact
tool name to get that tool's argument schema, which is the same schema `tools/list`
advertises in full mode.

A query is one of three things, and there is no directive syntax:

```
tool_search(query="dependency trace")                    # keywords, ranked
tool_search(query="trace_dependencies")                  # one name, that tool alone
tool_search(query="find_symbol,find_callers")            # a list of names, in order
tool_search(query="mcp__codegraph__find_symbol")         # the client's own spelling
```

A query that is nothing but tool names is resolved rather than ranked: it returns
exactly those tools, in the order asked for, and a name may carry the client's
`mcp__<server>__` prefix. One unrecognized token makes the whole query keywords
again. A leading `word:` prefix borrowed from another tool is reported in `note`
rather than searched for literally, and a result that reached no tool's name or
category says so in `note` instead of reading as a recommendation.

`tool_call` invokes the canonical tool: the same argument validation, the same
handler, and the same result. `detail`, `format=compact`, `max_tokens`, and
`cursor` all behave exactly as they do on a direct call, and errors arrive as the
target tool's own error. The tool tables above stay the reference for what each
tool does and what it accepts.

The mode is chosen at startup and fixed for the life of the server; no tool can
change it. Restart with the other mode to switch.

[Back to Contents](#contents)

---

## Index and database behavior

`codegraph index . --rebuild` performs a full reindex and replaces the v2 database; use it after parser or indexer changes when stale rows must be cleared. It requires exclusive database access.

Normal `codegraph update .` upgrades supported parser profiles and versioned resolver policies. Resolver-only policy changes re-evaluate existing edges without reparsing unchanged source; later updates are no-ops. Newer or unreadable policy markers refuse affected work before graph writes. Parser-fact changes still require a parser profile upgrade.

Parser profile IDs identify the implementation and semantics used to decide whether unchanged files need reparsing. A separate parser-family generation records directional compatibility per repository and language, including CGO and no-CGO Python. Updates upgrade missing or older generations and reparse as needed; newer or malformed generations refuse affected work before scan writes. Full or forced indexing checks every language policy, even when a language filter limits parsing. A parser family shares a generation only while its implementations have the same persisted semantics.

Use `codegraph clean .` for database maintenance such as WAL checkpointing, VACUUM, FTS optimize, ANALYZE, and incremental vacuum.

## Repository state

CodeGraph writes state only for a repository you select explicitly.

- **Creation.** Only `codegraph init`, `codegraph index`/`update`/`watch`, and the MCP `index_repo` tool create `.codegraph/` and the graph database. Read-only commands (`stats`, the query commands, `graph`, `visualize`, `affected-tests`, `doctor`, `audit`, `explain`, `safe-to-edit`, `version`, `--help`) and `clean` open an existing database or report "not indexed"; they create nothing.
- **`serve` root selection.** With `--repo-root` (or a positional path), serve uses that directory. If it is not indexed yet, initialize and `tools/list` still work, other tools report "not indexed", and `index_repo` creates the database. Without a root, serve uses the git toplevel of its working directory only when that toplevel already has a graph database. Otherwise it starts with no active repository: the client connects, every tool (including `index_repo`) returns an error explaining how to select one, and nothing is written. It never falls back to the working directory itself. The chosen root and the reason are printed to stderr.
- **One server, one repository.** A tool argument can name the active repository but never select another one.
- **Worktrees.** Each git worktree is its own repository with its own `.codegraph/`. A linked worktree never reads or redirects to its main checkout's database, so index each worktree you want to query.
- **Identity.** The database path and the repository row both use the canonical root (absolute, symlinks resolved), so a symlinked spelling opens the same database. A database whose recorded root differs from the requested root (for example, a moved repository or a copied `.codegraph/`) is reported, not rebound. Run `codegraph index <path> --rebuild` to replace it.
- **Exclusions.** Indexing and `watch` always skip `.codegraph/` and CodeGraph database files (`codegraph.sqlite*`, `codegraph.v2.sqlite*`, `codegraph.v2-*.sqlite*`, including WAL, SHM, journal and `.scan.lock` files), regardless of the `exclude` list in `.codegraph/config.json`.

## Database compatibility

- **v1 databases.** v2 stores its graph in `.codegraph/codegraph.v2.sqlite` in the repository (custom and global stores use `codegraph.v2-<repo-hash>.sqlite`). A v1 `codegraph.sqlite` is not imported, migrated or modified, and both can coexist. The first v2 run needs a full `codegraph index .`.
- **Development indexes from before the v2 baseline** are refused before any write with `unsupported pre-v2 development index ...; rebuild with: codegraph index <repo-path> --rebuild`.
- **Indexes created from the v2 baseline** (`v2-20261002`) upgrade in place through the embedded SQLite migrations (currently up to 013) when opened. Parser profile and resolver policy changes are then applied by the next `update`.
- **Newer databases.** A database that records a migration newer than the running binary is refused; use a binary at least as new as the one that wrote it.
- **Rebuilds** (`codegraph index . --rebuild`) need exclusive database access: stop `codegraph serve` and `codegraph watch` for that repository first. A rebuild refuses while a `codegraph watch` of the same database is running, before it removes anything: the watcher keeps the database file it opened and would go on writing to the replaced one. `codegraph watch` opens the database and takes its watcher lock under the repository writer lock that a rebuild holds until the new database is written, so a watcher that is starting is covered too, and `watch` refuses to start while an index, update or rebuild of that repository runs.

## Version

~~~bash
codegraph --version
codegraph version
~~~

These commands print the installed local version without contacting GitHub.

`codegraph licenses` prints CodeGraph's license and the third-party notices
(`THIRD_PARTY_NOTICES`) embedded in the binary, offline and without the
release archive's files.


## Result Limits

Every public query returns a bounded page. The bounds exist so that one
mistyped argument cannot spend a model's entire context, or make SQLite sort a
repository into memory.

| Argument | Default | Maximum | Applies to |
| --- | --- | --- | --- |
| `limit` | 20 | **500** | every paged query at `detail=card` |
| `limit` | 20 | **200** | `detail=skeleton` |
| `limit` | 20 | **50** | `detail=excerpt` and `detail=full` |
| `offset` | 0 | uncapped | every paged query |
| `depth` | 2 (impact), 3 (trace) | **10** | `get_impact_radius`, `trace_dependencies` |
| `symbols`, `files` | — | **500 items** | batch arguments that cost one lookup each |
| `max_steps` | agent default | **20** | `agentic_query` |
| `examples` | 5 | **100** | `audit` |

Rules worth knowing:

- **Above the maximum is an error, not a trim.** A request for 100000000 rows
  is refused with a message naming the bound. Silently returning 500 would tell
  the caller something false about its own request.
- **`limit=0` still means "use the default".** That convention is unchanged.
  A negative `limit` or `offset` is an error; it never had a meaning.
- **Pagination is untouched.** The maximum bounds one page, not the result set,
  so `limit=100&offset=100000` is an ordinary request. Walking pages returns
  every row exactly once, in stable order.
- **`format` and `detail` cannot raise a bound.** `format` chooses how rows are
  written, never how many exist, so `format=compact` obeys the same ceiling as
  JSON. `detail` *lowers* it, because a record carrying source text costs
  several times what a card costs.
- **Traversals say when a page is partial.** `get_impact_radius` and
  `trace_dependencies` report the full traversal size alongside the page and set
  `truncated`, so a bounded answer never reads as a complete one.
- **Rejection happens before the query runs**, so an oversized request costs a
  comparison rather than a scan.
- **Two tools keep their own policy**, because both were already bounded and
  both clamp rather than reject: `tool_search` (max 20) and the hidden
  `usage_stats` (max 200). `context_for_task` keeps its own `max_tokens` budget
  and cursor.
- **`graph export` is not a query page.** It streams, and `--limit 0` still
  means "the whole repository". Only the non-streaming paged form is bounded, at
  100000, and the error points back at `--limit 0`.

The MCP schema is the machine-readable source: every bounded argument publishes
its `minimum` and `maximum`, so a client can read the limit instead of
discovering it by being refused. The CLI enforces the same numbers.

### Missing things and errors

An empty result and a missing entity are different answers and stay different:

- a search with no matches is a valid empty result, not an error;
- an indexed symbol that genuinely has no related tests returns an empty list;
- symbol targets in callers, callees, impact, trace, and related-test queries
  prefer exact qualified names before name fallbacks; multiple candidates at the
  selected tier fail closed as ambiguous, distinct from a missing seed;
- a real database failure stays a database error and is never relabelled
  "not found".

---

## Usage / Token Meter

CodeGraph meters its own context cost so the savings above are observable rather
than claimed. The meter is entirely local: it lives in the running MCP server,
holds only numbers, and there is no telemetry, no network call, and no database
write. One server lifetime is one session; restarting `serve` resets it.

**`estimated_tokens` is a deterministic size estimate — `ceil(bytes / 4)` — not a
provider's tokenizer and not billing usage.** Treat it as a stable way to compare
two responses, not as a number to reconcile against an invoice.

### What is measured

Only the model-visible layer:

| Event | Request | Response |
|---|---|---|
| `tools/list` | the params object | the serialized tool-definition array |
| `tools/call` | the arguments object as sent | the tool content text, or the error document that replaced it |

JSON-RPC ids, the result envelope, and stdio framing are excluded — they are
bytes on a pipe, not bytes a model reads. A `format=compact` response is measured
as the compact document itself, before any transport escaping.

### Reading the report

`usage_stats` is registered but advertised nowhere, so neither tool surface grows
by a byte for having a meter. Call it by exact name in either mode:

```json
{"jsonrpc":"2.0","id":1,"method":"tools/call",
 "params":{"name":"usage_stats","arguments":{}}}
```

In gateway mode it is also discoverable — `tool_search("usage tokens")` finds it,
and `tool_call(name="usage_stats", arguments={})` runs it.

The per-tool table is bounded: it returns the 25 most expensive rows by default
alongside a `tools_total` count, and `limit` changes that. Session, discovery,
and invocation totals always cover every call, so trimming loses detail, never
accuracy.

Pass `reset: true` to take a snapshot and clear the counters in one atomic step.
That clears meter counters only — never graph or session data.

The snapshot covers usage up to, but not including, the call that asked for it —
a response cannot report its own size before it exists. That call is booked
afterwards and appears in the next snapshot, including after a `reset`: the new
window opens with the resetting call already in it.

`codegraph serve --usage-summary` prints the same report to **stderr** once at
exit, for clients that would rather not spend a tool call on it. It never touches
stdout, which is the MCP transport.

### Attribution

A row names the canonical tool that ran, with a `via` dimension for how it was
reached. A gateway `tool_call` is charged to its target, once:

```json
{"name": "search_symbols", "via": "direct",  "format": "json",    "detail": "card", "calls": 1, "response_estimated_tokens": 3048},
{"name": "search_symbols", "via": "gateway", "format": "compact", "detail": "card", "calls": 1, "response_estimated_tokens": 1768}
```

`tool_search` is a real model-visible call and gets its own row. `format` and
`detail` buckets appear only for tools that accept those arguments, and an
omitted `detail` is reported as the real effective default (`card`), so
"how much does `full` cost versus `card`?" is answerable from one session's data.
Dimensions come from closed sets — a tool name from the registry, an invocation
path, an encoding, a detail level — so nothing a caller types can become a metric
label, and no argument, task string, or payload is ever retained.

---

## CLI Reference

```bash
# Setup
codegraph install                         # Auto-configure AI tools
codegraph install --tool-mode gateway     # Auto-configure with the reduced tool surface
codegraph doctor                          # Check installation health
codegraph config show                     # Show current config
codegraph --version                       # Print current version
codegraph version                          # Print current version
codegraph licenses                        # Print embedded license and third-party notices
codegraph inspect-jvm-class --input Api.class --inspector-dir INSPECTOR_DIR --java /path/to/java --trust-inspector

# Indexing
codegraph index <path>                    # Full index
codegraph update <path>                   # Incremental update
codegraph watch <path>                    # Watch and auto-reindex
codegraph clean <path>                    # Clean database

# MCP Server
codegraph serve [--repo-root <path>]      # Start MCP server (see "Repository state" below)
codegraph serve --tool-mode gateway       # Start with the reduced tool surface
codegraph serve --usage-summary           # Print the local context-usage report to stderr on exit

# Graph audit
codegraph audit <path>                    # Audit the indexed graph for integrity/trust issues
codegraph audit <path> --examples 0       # Counts only, no examples
codegraph audit <path> --fail-on error    # Exit non-zero when the graph has error findings

# Architectural constraints (see docs/constraints.md)
codegraph index . && codegraph check_constraints .   # Exit 0 ok, 1 violations, 2 cannot evaluate
codegraph check-constraints . --config rules.json    # Alias; evaluate another constraints document
codegraph check_constraints . --strict-freshness     # Also exit 3 stale, 4 unknown, 5 no full scan at HEAD
codegraph safe_to_edit . --symbol pkg.Func           # Exit 1 CAUTION/UNSAFE, 2 invalid, 3 stale, 4 unknown, 5 coverage

# Git history (see docs/git-history.md)
codegraph file_history <path>             # Files with the most recent-window commits first
codegraph file_history <path> --file F    # History of one or more files
codegraph file_history <path> --file F --symbols  # Plus each symbol's last-touching commit (git blame)

# Edge explanations (see docs/explain.md)
codegraph explain . --file cmd/main.go --line 13     # Why each edge on that line is (un)resolved
codegraph explain . --edge-id 1234                   # One edge by id

# Query latency benchmark (read-only; never indexes or migrates)
codegraph bench-queries <path>                    # Benchmark local graph queries on an indexed repo
codegraph bench-queries <path> --runs 50          # More samples for a tighter p95
codegraph bench-queries <path> --budget-ms 25     # Report against a stricter budget
codegraph bench-queries <path> --fail-over-budget # Exit non-zero after printing the report

# Query
codegraph stats <path>                    # Graph statistics
codegraph find-symbol <path> <query>      # Find symbols
codegraph search <path> <query>           # Full-text symbol search
codegraph callers <path> --symbol <name>  # Find callers
codegraph callees <path> --symbol <name>  # Find callees
codegraph impact <path> --symbol <name>   # Impact analysis

# Testing
codegraph affected-tests [--stdin] <files>  # Tests affected by changed files

# Visualization & Export
codegraph visualize [--repo-root <path>]    # Interactive D3.js graph (auto-detects repo root)
codegraph graph export <path> --format dot  # Export as Graphviz DOT
codegraph graph export <path> --format json # Export as JSON

# Benchmarking
codegraph benchmark                         # Token savings benchmark
```

### Affected Tests with Git

```bash
# Find tests affected by uncommitted changes
git diff --name-only | codegraph affected-tests --stdin

# CI integration
TESTS=$(git diff --name-only HEAD~1 | codegraph affected-tests --stdin)
go test $TESTS
```

### Change risk gate

`codegraph diff` scores the dependents a change breaks or rebinds, citing each
relationship (see `docs/change-risk.md`). The gate is opt-in and prints the full
JSON before deciding the exit code:

```bash
# exit 0 below 25, 1 at or above, 2 invalid input, 3 risk cannot be assessed
codegraph diff origin/v2.0 HEAD --fail-on-risk medium

# allow incomparable graphs (exit 0 instead of 3)
codegraph diff origin/v2.0 HEAD --fail-on-risk 20 --insufficient-evidence pass
```

### Watch JSONL events

`codegraph watch --jsonl <path>` writes one JSON object per line. Event types are
additive: new types may appear in any release, so consumers should switch on
`type` and ignore types they do not recognize.

- `watch_started` is first; `watch_heartbeat` and `watch_flush_summary` report
  watcher counters periodically; `watch_stopped` is the final event when the
  command returns.
- `watch_status` reports this invocation's local lifecycle with `repo_root`,
  `repo_id`, `run_state` and `observed_at` (UTC RFC3339Nano, sampled when the
  line is written). `run_state` is `starting`, then `watching` once watcher
  setup has succeeded, then a terminal `stopped` (with `reason`: `completed`,
  `signal`, `context_canceled` or `context_deadline_exceeded`) or `failed`
  (with a sanitized `error`). A `signal` stop also names it in `signal`
  (`interrupt` or `terminated`). Cancellation before readiness goes from `starting`
  straight to `stopped`. The terminal status immediately precedes
  `watch_stopped`.

Once its store is open, the first SIGINT or SIGTERM makes `watch` cancel and
join the watcher, write the terminal `watch_status` (`reason: "signal"`) and
`watch_stopped` events (with `--jsonl`), close the store and exit with 128
plus the signal number (130 or 143). If the shutdown races a watcher failure
and that error is returned instead of the cancellation, the run reports
`failed` with that error and exits as for that error. `watch_stopped` does not mean the store
is already closed; wait for the process to exit for that. A signal that
arrives while the store is still opening, before `watch_started`, can end the
command with 130 or 143 and no events. Changes queued but not yet flushed stay
queued for the next run, and an interrupted reconciliation stays pending; it
is never reported as complete. A second signal kills a stalled shutdown.
SIGKILL and crashes emit no terminal events. Signal shutdown is tested on Unix
only; on Windows Ctrl+C is expected to take the same path but is untested.

`watch_status` is observational. It does not say the index is fresh, does not
describe other processes, and a process killed abruptly (SIGKILL, a crash)
emits no terminal event. Fatal error text in `watch_status.error` and `watch_stopped.error` has
the repository root replaced by `<repo>`, the home directory by `~`, and is
truncated to a bounded length.

Replace `--repo-root .` with nothing if you are already in the repo you want to inspect.

---

## Optional: Embeddings & Agentic Mode

codegraph works fully without any external services. Enable these for enhanced capabilities:

### Vector Embeddings (via Ollama)

Enables hybrid semantic search (vector + FTS):

```bash
# Install and pull embedding model
ollama pull nomic-embed-text

# Initialize repo config
codegraph config init --repo .
```

Edit `.codegraph/config.json`:

```json
{
  "embedding": {
    "enabled": true,
    "model": "nomic-embed-text"
  }
}
```

Then re-index to generate embeddings:

```bash
codegraph index . --force
```

### Agentic Reasoning (via Ollama)

The `agentic_query` tool uses a local LLM to reason over the graph with a ReAct loop:

```bash
ollama pull llama3.2
```

Edit `.codegraph/config.json`:

```json
{
  "agent": {
    "enabled": true,
    "model": "llama3.2"
  }
}
```

---

## Configuration

### Global config

| Platform | Path |
|---|---|
| macOS | `~/Library/Application Support/codegraph/config.json` |
| Linux | `${XDG_CONFIG_HOME:-~/.config}/codegraph/config.json` |
| Windows | `%AppData%\codegraph\config.json` |

### Repo config

Created with `codegraph config init --repo .` at `.codegraph/config.json`:

```json
{
  "include": [],
  "exclude": ["vendor/**", "node_modules/**"],
  "languages": [],
  "embedding": {
    "enabled": false,
    "model": "nomic-embed-text"
  },
  "agent": {
    "enabled": false,
    "model": "llama3.2"
  }
}
```

### Repo Root Resolution

At CLI startup, codegraph resolves the repo root using:

1. `--repo-root` CLI flag (or the positional repo argument)
2. `git rev-parse --show-toplevel` from the current working directory
3. `os.Getwd()` (current working directory)
4. Return error

An MCP server is opened for one active repository, resolved once by that startup
chain. The `repo_root` and `repo_path` tool parameters on `index_repo` and
`update_graph` remain accepted, but they may only **assert** the server's active
repository -- naming any other path (another repository, a parent directory, or a
subdirectory of the active root) is rejected with a repository scope violation
rather than retargeting the running server. Likewise, `paths` entries must name
locations inside the active repository; `../` traversal and absolute paths outside
the root are rejected. To index a different repository, start a server for it.

### Ignore file

Create `.codegraphignore` in the repo root (same syntax as `.gitignore`):

```
build/
dist/
*.generated.go
```

> **Note:** Common generated directories (`node_modules`, `.next`, `.nuxt`, etc.) are always skipped and cannot be un-ignored.

---

## Architecture

```
cmd/codegraph           CLI entrypoint
internal/
  agent/                Agentic reasoning (ReAct loop over Ollama)
  appname/              Centralized product and binary naming
  benchmark/            Benchmark run identity and artifact validation
  buildevidence/        Explicit Kotlin Gradle evidence artifact (export-gradle-evidence)
  audit/                Developer-only resolver-correctness harness (not a CLI/MCP command)
  classify/             Classification of unresolved edge targets (builtin/stdlib/external/unknown)
  cli/                  Command handlers and MCP auto-configuration
  compactfmt/           codegraph.compact/v1 encoding for format=compact
  config/               Config loading and path resolution
  constraints/          codegraph check_constraints / MCP check_constraints
  editsafety/           codegraph safe_to_edit / MCP safe_to_edit
  diff/                 codegraph diff / MCP diff (semantic graph diff between commits)
  detail/               Progressive symbol detail levels (card/skeleton/excerpt/full)
  doctor/               codegraph doctor diagnostics
  embedding/            Vector embedding (Ollama HTTP client, noop fallback)
  export/               JSON and DOT graph export
  framework/            Framework detection (20+ frameworks)
  gotool/               Go binary path hints for install and doctor output
  graph/                Core types (Symbol, Edge, Reference, …)
  graphaudit/           codegraph audit / MCP audit over an indexed graph
  indexer/              Repository scan, incremental updates, embedding
  jvmbinary/            Explicit bounded JVM binary inspection subprocess
  latency/              Percentile arithmetic shared by query benchmarks
  limits/               Shared page, depth, and batch size bounds
  logging/              slog logger construction
  mcp/                  MCP stdio server (32 advertised tools)
  parser/               Parser interface and adapters
    treesitter/         Tree-sitter adapters (CGO builds)
    golang/             Go go/ast parser (CGO_ENABLED=0 builds)
    python/             Pure-Go Python parser (CGO_ENABLED=0 builds; binding helpers reused by tree-sitter)
    heuristic/          Regex symbol/import parsers for the other languages (CGO_ENABLED=0 builds)
    gofixture/          Shared Go fixtures both Go adapters are tested against
  platform/             Cross-platform path and OS helpers
  query/                Query orchestration and hybrid search
  querybench/           Read-only query latency benchmark (bench-queries)
  search/               Package doc only (no code)
  store/                SQLite storage, migrations, edge resolution, graph analytics
  texttoken/            Token weighting for full-text and semantic ranking
  tokenest/             Deterministic token estimator (ceil(bytes/4))
  usage/                In-process MCP context-usage meter (serve --usage-summary)
  version/              Build and runtime version reporting
  versioncheck/         Opt-out release check (CODEGRAPH_NO_UPDATE_CHECK, DO_NOT_TRACK)
  viz/                  Interactive D3.js graph visualization
  watcher/              File watch and debounced updates
```

---

## Building from Source

```bash
git clone https://github.com/isink17/codegraph
cd codegraph
go build ./cmd/codegraph
go test ./...
```

Requires Go 1.26.0 or newer and a C compiler for the tree-sitter CGo bindings.

For a clean rebuild after parser/indexer changes:

```bash
codegraph index . --rebuild
```

This rebuild path needs exclusive access to the repo database. If it fails because another `codegraph` process is holding the DB, stop that process and retry.

### Continuous integration

Pull requests target the `v2.0` branch. A change that touches only `CHANGELOG.md`, `README.md` or Markdown files under `docs/` runs a short documentation check (`git diff --check`, valid UTF-8, closed code fences, working relative links); every change, docs-only included, also runs the public boundary check. Any change that is not docs-only, including a mix of documentation and code, runs native tests on Ubuntu plus the required race, quality, no-CGO and JVM binary inspector jobs. The `windows-stress` label forces the full configured non-docs CI suite and runs the advisory `test-windows` job on the hosted `windows-latest` runner; that job also runs on every push to `v2.0` that is not docs-only, and it is not part of the required `ci` check. macOS remains officially supported, but native macOS tests run locally rather than in GitHub Actions. For each relevant PR, run these commands on the exact candidate HEAD before merge and record the full HEAD SHA, macOS version/architecture, Go version, exact commands and pass/fail results in the PR validation evidence:

```sh
go test -timeout 20m ./...
go vet ./...
go build ./cmd/codegraph
```

Also run focused race tests and JVM/Gradle checks when the changed area requires them, recording their exact commands and results. This local evidence is separate from hosted CI: the aggregate `ci` check does not verify macOS, and the `v2.0` branch ruleset does not automatically enforce local macOS validation.

---

## Known limitations and scope of 2.0

- **Static, partial models.** Relationships come from parsed source and per-language static scope models, never from running code or a build. Dynamic dispatch, reflection, runtime loading and anything the models do not cover stay unresolved; see [language scope models](scope-models.md).
- **Builds are never run implicitly.** `index`, `update`, `watch`, `serve` and the MCP indexing tools never run Gradle, Maven or project build scripts. Only the explicit [`export-gradle-evidence`](gradle-evidence.md) command runs a build tool, and nothing consumes its artifact for resolution yet.
- **`safe_to_edit` never answers `SAFE`.** No isolation rule is implemented; see [safe to edit](safe-to-edit.md).
- **Reduced non-CGO builds.** See [Supported languages](#supported-languages).
- **Not in 2.0:** signed or notarized binaries, Homebrew and Scoop packages, risk scoring of edits, and further language-quality work beyond what each language's documentation states. The npm installer package is prepared and is published separately after the GitHub Release.

## Further documentation

- [Architecture notes](architecture.md)
- [Language scope models](scope-models.md) and [Ruby scope and limitations](ruby-scope.md)
- [Language recertification snapshot](language-recertification-2026-10.md)
- Grammar provenance: [Dart](dart-grammar-provenance.md), [HCL](hcl-grammar-provenance.md), [Lua](lua-grammar-provenance.md), [Scala](scala-grammar-provenance.md)
- [Edge explanations (`explain`)](explain.md)
- [Safe to edit](safe-to-edit.md)
- [Architectural constraints](constraints.md)
- [Git history](git-history.md)
- [Kotlin Gradle evidence](gradle-evidence.md)
- [Benchmark methodology](benchmark-methodology.md) and the [v2.0 performance baseline](performance.md)
- [AI assistant guidance](ai-assistant-guidance.md)
- [npm release procedure](../npm/RELEASE.md)
- [Changelog](../CHANGELOG.md)

## License

This project is licensed under the **Functional Source License, Version 1.1, Apache 2.0 Future License** (`FSL-1.1-Apache-2.0`).

On the Change Date in `LICENSE` (March 18, 2028) the software becomes available under the Apache License 2.0 (the Change License). See [`LICENSE`](../LICENSE) for full terms.
