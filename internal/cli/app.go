package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	codegraph "github.com/isink17/codegraph"
	"github.com/isink17/codegraph/internal/appname"
	"github.com/isink17/codegraph/internal/config"
	"github.com/isink17/codegraph/internal/detail"
	"github.com/isink17/codegraph/internal/doctor"
	"github.com/isink17/codegraph/internal/embedding"
	"github.com/isink17/codegraph/internal/export"
	"github.com/isink17/codegraph/internal/gotool"
	"github.com/isink17/codegraph/internal/graph"
	"github.com/isink17/codegraph/internal/graphaudit"
	"github.com/isink17/codegraph/internal/indexer"
	"github.com/isink17/codegraph/internal/limits"
	"github.com/isink17/codegraph/internal/logging"
	"github.com/isink17/codegraph/internal/mcp"
	"github.com/isink17/codegraph/internal/platform"
	"github.com/isink17/codegraph/internal/query"
	"github.com/isink17/codegraph/internal/store"
	"github.com/isink17/codegraph/internal/usage"
	"github.com/isink17/codegraph/internal/version"
	"github.com/isink17/codegraph/internal/versioncheck"
	"github.com/isink17/codegraph/internal/viz"
	"github.com/isink17/codegraph/internal/watcher"
)

var startupVersionCheck = versioncheck.NotifyIfOutdated

type stringListFlag []string

func (s *stringListFlag) String() string {
	return strings.Join(*s, ",")
}

func (s *stringListFlag) Set(value string) error {
	*s = append(*s, value)
	return nil
}

func Run(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 || isRootHelpFlag(args[0]) {
		printRootHelp(stdout)
		return nil
	}
	if isRootVersionFlag(args[0]) {
		return runVersion(stdout)
	}
	// version and licenses run before the release check and config load: they
	// must work offline and without a config file.
	if args[0] == "version" || args[0] == "licenses" || args[0] == "inspect-jvm-class" {
		cmd, ok := lookupCommand(args[0])
		if !ok {
			return fmt.Errorf("unknown command %q", args[0])
		}
		if hasHelpFlag(args[1:]) {
			printCommandHelp(stdout, cmd, args[0])
			return nil
		}
		return cmd.run(ctx, config.Config{}, stdout, stderr, args[0], args[1:])
	}

	startupVersionCheck(ctx, stderr)

	globalCfg, err := config.Load()
	if err != nil {
		return err
	}
	logger := logging.New(globalCfg.DefaultLogLevel, stderr)
	_ = logger

	invokedName := args[0]
	cmd, ok := lookupCommand(invokedName)
	if !ok {
		return fmt.Errorf("unknown command %q", invokedName)
	}

	// Per-command help: `<binary> <command> --help|-h`.
	if hasHelpFlag(args[1:]) {
		printCommandHelp(stdout, cmd, invokedName)
		return nil
	}

	if err := cmd.run(ctx, globalCfg, stdout, stderr, invokedName, args[1:]); err != nil {
		// Treat user-invoked flag help as success (handlers may return flag.ErrHelp).
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	return nil
}

func isRootHelpFlag(arg string) bool {
	switch arg {
	case "-h", "--help":
		return true
	default:
		return false
	}
}

func isRootVersionFlag(arg string) bool {
	switch arg {
	case "-v", "--version":
		return true
	default:
		return false
	}
}

func hasHelpFlag(args []string) bool {
	for _, a := range args {
		if isRootHelpFlag(a) {
			return true
		}
	}
	return false
}

// runLicenses prints CodeGraph's license and the third-party notices embedded
// in the binary, so they are available without the release archive's files.
func runLicenses(stdout io.Writer) error {
	_, err := io.WriteString(stdout, codegraph.License+"\n"+codegraph.ThirdPartyNotices)
	return err
}

func runVersion(stdout io.Writer) error {
	_, err := fmt.Fprintf(stdout, "%s %s\n", appname.BinaryName, version.Current())
	return err
}

// isJSONEmpty mirrors `encoding/json`'s `omitempty` rules so reflection-based
// envelope builders produce the same output shape as a `json.Marshal` round-trip.
func isJSONEmpty(v reflect.Value) bool {
	switch v.Kind() {
	case reflect.Array, reflect.Map, reflect.Slice, reflect.String:
		return v.Len() == 0
	case reflect.Bool:
		return !v.Bool()
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return v.Int() == 0
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return v.Uint() == 0
	case reflect.Float32, reflect.Float64:
		return v.Float() == 0
	case reflect.Interface, reflect.Pointer:
		return v.IsNil()
	}
	return false
}

func parseOptionalRepoRootArg(fs *flag.FlagSet, args []string, repoRootFlag *string, defaultRepoRoot string) (string, error) {
	repoRootArg := ""
	parseArgs := args
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		repoRootArg = args[0]
		parseArgs = args[1:]
	}
	if err := fs.Parse(parseArgs); err != nil {
		return "", err
	}
	if repoRootArg == "" && fs.NArg() > 0 {
		repoRootArg = fs.Arg(0)
	}
	repoRoot := strings.TrimSpace(*repoRootFlag)
	if repoRoot == "" {
		repoRoot = strings.TrimSpace(repoRootArg)
	}
	if repoRoot == "" {
		repoRoot = defaultRepoRoot
	}
	return repoRoot, nil
}

func runDoctor(ctx context.Context, cfg config.Config, stdout io.Writer, args []string) error {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fix := fs.Bool("fix", false, "apply non-destructive fixes")
	deep := fs.Bool("deep", false, "run deeper (potentially slow) diagnostics, including integrity_check")
	repoRootFlag := fs.String("repo-root", "", "repository root to inspect (optional)")

	repoRootCandidate, err := parseOptionalRepoRootArg(fs, args, repoRootFlag, "")
	if err != nil {
		return err
	}
	repoRoot, err := config.ResolveRepoRoot(repoRootCandidate, "")
	if err != nil {
		return err
	}

	dbPath := ""
	if repoRoot != "" {
		canonical, err := store.CanonicalRepoPath(repoRoot)
		if err != nil {
			return err
		}
		if dbPath, err = existingRepoDBPath(cfg, repoRoot, canonical); err != nil {
			return err
		}
	}

	report, err := doctor.RunWithOptions(doctor.Options{
		Fix:       *fix,
		DBPath:    dbPath,
		Deep:      *deep,
		Languages: newDefaultRegistry().SupportedLanguages(),
	})
	if err != nil {
		return err
	}
	return writeJSON(stdout, report)
}

// runAudit audits an already-indexed repository graph.
//
// Three properties of this handler are contractual, not incidental:
//
//   - It never indexes and never writes. It resolves the database path with
//     repoDBPathsForRepo rather than dbPathForRepo, because the latter creates
//     the artifacts directory when no database is found, and it opens with
//     store.OpenReadOnly, which refuses a missing file instead of creating one
//     and never migrates. A repository that was never indexed produces an
//     actionable error, not an empty report about a database this command just
//     brought into existence.
//   - The report is written to stdout before any --fail-on policy is applied,
//     so the JSON is byte-identical under every policy and only the exit code
//     differs.
//   - Findings are not command failures by default. See graphaudit.FailOnNone.
func runAudit(ctx context.Context, cfg config.Config, stdout io.Writer, args []string) error {
	fs := flag.NewFlagSet("audit", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	repoRootFlag := fs.String("repo-root", "", "repository root to audit (optional)")
	examples := fs.Int("examples", graphaudit.DefaultExampleLimit, "maximum examples per finding (0 for counts only)")
	failOnFlag := fs.String("fail-on", string(graphaudit.FailOnNone), "exit non-zero on findings: none, error, or warning")

	repoRootCandidate, err := parseOptionalRepoRootArg(fs, args, repoRootFlag, "")
	if err != nil {
		return err
	}
	failOn, err := graphaudit.ParseFailOn(*failOnFlag)
	if err != nil {
		return err
	}
	if *examples < 0 {
		return fmt.Errorf("invalid --examples %d: want 0 or more", *examples)
	}
	// The same ceiling the MCP `audit` tool enforces. The argument multiplies
	// per-finding example queries, so an unbounded value is a work multiplier
	// rather than a bigger page.
	if *examples > limits.MaxAuditExamples {
		return fmt.Errorf("invalid --examples %d: want at most %d", *examples, limits.MaxAuditExamples)
	}
	opened, err := openIndexedRepoReadOnly(ctx, cfg, repoRootCandidate)
	if err != nil {
		return err
	}
	defer opened.Close()
	s, repo, repoRoot, dbPath := opened.Store, opened.Repo, opened.Root, opened.DBPath

	// A negative ExampleLimit means "counts only" to graphaudit, while 0 means
	// "use the default". The CLI spells counts-only as --examples 0, so the
	// zero case is translated rather than passed through.
	exampleLimit := *examples
	if exampleLimit == 0 {
		exampleLimit = -1
	}

	report, err := graphaudit.Run(ctx, s, graphaudit.Options{
		RepoID:       repo.ID,
		ExampleLimit: exampleLimit,
		Repository: graphaudit.Repository{
			Root:          repoRoot,
			CanonicalPath: repo.CanonicalPath,
			DBPath:        dbPath,
		},
	})
	if err != nil {
		return err
	}
	if err := writeJSON(stdout, report); err != nil {
		return err
	}
	if failOn.ShouldFail(report.Status) {
		return fmt.Errorf("audit status %s violates --fail-on %s", report.Status, failOn)
	}
	return nil
}

func runFileHistory(ctx context.Context, cfg config.Config, stdout io.Writer, args []string) error {
	fs := flag.NewFlagSet("file_history", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	repoRootFlag := fs.String("repo-root", "", "repository root (optional)")
	var q store.GitHistoryQuery
	fs.Func("file", "repository-relative file; repeatable", func(v string) error {
		q.Paths = append(q.Paths, v)
		return nil
	})
	fs.StringVar(&q.PathPrefix, "path-filter", "", "path prefix")
	fs.IntVar(&q.Limit, "limit", 0, "page size")
	fs.IntVar(&q.Offset, "offset", 0, "page offset")
	fs.BoolVar(&q.Symbols, "symbols", false, "add symbol-level last-touched history to each --file")
	repoRootCandidate, err := parseOptionalRepoRootArg(fs, args, repoRootFlag, "")
	if err != nil {
		return err
	}
	// The same bounds the MCP tool enforces before it runs.
	if q.Limit < 0 || q.Limit > limits.MaxPage {
		return fmt.Errorf("invalid --limit %d: want 0 to %d", q.Limit, limits.MaxPage)
	}
	if q.Offset < 0 {
		return fmt.Errorf("invalid --offset %d: want 0 or more", q.Offset)
	}
	if len(q.Paths) > limits.MaxBatchItems {
		return fmt.Errorf("too many --file values: at most %d", limits.MaxBatchItems)
	}
	opened, err := openIndexedRepoReadOnly(ctx, cfg, repoRootCandidate)
	if err != nil {
		return err
	}
	defer opened.Close()
	result, err := opened.Store.GitHistory(ctx, opened.Repo.ID, q)
	if err != nil {
		return err
	}
	return writeJSON(stdout, result)
}

func runConfig(cfg config.Config, stdout io.Writer, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: %s config <show|edit-path|validate|init>", appname.BinaryName)
	}
	switch args[0] {
	case "show":
		path, err := config.ConfigPath()
		if err != nil {
			return err
		}
		return writeJSON(stdout, map[string]any{
			"path":   path,
			"config": cfg,
		})
	case "edit-path":
		path, err := config.ConfigPath()
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(stdout, path)
		return err
	case "validate":
		issues := validateConfig(cfg)
		if issues == nil {
			issues = []string{}
		}
		path, err := config.ConfigPath()
		if err != nil {
			return err
		}
		return writeJSON(stdout, map[string]any{
			"path":   path,
			"valid":  len(issues) == 0,
			"issues": issues,
		})
	case "init":
		fs := flag.NewFlagSet("config init", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		repoRootFlag := fs.String("repo", "", "repository root")
		force := fs.Bool("force", false, "overwrite existing repo config")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		repoRoot := strings.TrimSpace(*repoRootFlag)
		if repoRoot == "" && fs.NArg() > 0 {
			repoRoot = strings.TrimSpace(fs.Arg(0))
		}
		if repoRoot == "" {
			repoRoot = "."
		}
		absRepoRoot, err := filepath.Abs(repoRoot)
		if err != nil {
			return err
		}
		cfgPath := config.RepoConfigPath(absRepoRoot)
		if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
			return err
		}
		if !*force {
			if _, err := os.Stat(cfgPath); err == nil {
				return fmt.Errorf("repo config already exists: %s (use --force to overwrite)", cfgPath)
			} else if !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		repoCfg := config.RepoConfig{
			Include:          []string{"**/*"},
			Exclude:          append(config.DefaultExcludes, config.HardcodedSkips...),
			Languages:        append([]string(nil), cfg.DefaultLanguages...),
			WatchDebounce:    cfg.WatchDebounce,
			SemanticMaxTerms: 8,
			MaxFileSizeBytes: 8 * 1024 * 1024,
			ParseErrorPolicy: "best_effort",
		}
		data, err := json.MarshalIndent(repoCfg, "", "  ")
		if err != nil {
			return err
		}
		if err := os.WriteFile(cfgPath, append(data, '\n'), 0o644); err != nil {
			return err
		}
		return writeJSON(stdout, map[string]any{
			"path":      cfgPath,
			"repo_root": absRepoRoot,
			"created":   true,
		})
	default:
		return fmt.Errorf("unknown config subcommand %q", args[0])
	}
}

type benchmarkMetric struct {
	NsPerOp     float64 `json:"ns_per_op,omitempty"`
	BytesPerOp  float64 `json:"bytes_per_op,omitempty"`
	AllocsPerOp float64 `json:"allocs_per_op,omitempty"`
}

type benchmarkBaseline struct {
	CreatedAt  string                     `json:"created_at"`
	Command    []string                   `json:"command"`
	Count      int                        `json:"count"`
	Benchtime  string                     `json:"benchtime"`
	GoVersion  string                     `json:"go_version,omitempty"`
	GOOS       string                     `json:"goos,omitempty"`
	GOARCH     string                     `json:"goarch,omitempty"`
	GOMAXPROCS string                     `json:"gomaxprocs,omitempty"`
	NumCPU     int                        `json:"num_cpu"`
	CWD        string                     `json:"cwd"`
	SQLite     string                     `json:"sqlite_driver,omitempty"`
	BenchCtx   map[string]any             `json:"bench_ctx,omitempty"`
	Env        map[string]string          `json:"env,omitempty"`
	Benchmarks map[string]benchmarkMetric `json:"benchmarks"`
}

func parseBenchmarkMetrics(output string) map[string]benchmarkMetric {
	metrics := make(map[string]benchmarkMetric)
	for line := range strings.SplitSeq(output, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "Benchmark") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		name := fields[0]
		var m benchmarkMetric
		for i := 0; i+1 < len(fields); i++ {
			value, err := strconv.ParseFloat(fields[i], 64)
			if err != nil {
				continue
			}
			switch fields[i+1] {
			case "ns/op":
				m.NsPerOp = value
			case "B/op":
				m.BytesPerOp = value
			case "allocs/op":
				m.AllocsPerOp = value
			}
		}
		if m.NsPerOp != 0 || m.BytesPerOp != 0 || m.AllocsPerOp != 0 {
			metrics[name] = m
		}
	}
	return metrics
}

func computeMetricDelta(current, baseline benchmarkMetric) map[string]any {
	out := map[string]any{}
	add := func(name string, cur, base float64) {
		if cur == 0 && base == 0 {
			return
		}
		item := map[string]any{
			"current":  cur,
			"baseline": base,
		}
		if base != 0 {
			item["delta_pct"] = ((cur - base) / base) * 100.0
		}
		out[name] = item
	}
	add("ns_per_op", current.NsPerOp, baseline.NsPerOp)
	add("bytes_per_op", current.BytesPerOp, baseline.BytesPerOp)
	add("allocs_per_op", current.AllocsPerOp, baseline.AllocsPerOp)
	return out
}

func extractBenchmarkContext(output string) map[string]any {
	// Keep this intentionally narrow: only pull a few high-signal markers that help
	// interpret perf comparisons (fixture sizing, driver selection, etc.).
	keys := []string{
		"fixture_files",
		"sqlite_driver",
		"sqlite_profile",
	}
	out := map[string]any{}
	for line := range strings.SplitSeq(output, "\n") {
		line = strings.TrimSpace(line)
		for _, k := range keys {
			needle := k + "="
			idx := strings.Index(line, needle)
			if idx == -1 {
				continue
			}
			raw := strings.TrimSpace(line[idx+len(needle):])
			if raw == "" {
				continue
			}
			switch k {
			case "fixture_files":
				if n, err := strconv.Atoi(raw); err == nil {
					out[k] = n
				}
			default:
				out[k] = raw
			}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func runBenchmark(ctx context.Context, stdout io.Writer, args []string) error {
	fs := flag.NewFlagSet("benchmark", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	count := fs.Int("count", 1, "number of benchmark runs")
	benchtime := fs.String("benchtime", "100ms", "benchmark time per test")
	saveBaseline := fs.Bool("save-baseline", true, "save current benchmark result as baseline")
	files := fs.Int("files", 0, "fixture file count (sets CODEGRAPH_BENCH_FILES)")
	sqliteProfile := fs.String("sqlite-profile", "", "SQLite performance profile for benchmarks (sets CODEGRAPH_BENCH_SQLITE_PROFILE)")
	gomaxprocs := fs.Int("gomaxprocs", 0, "GOMAXPROCS for benchmark subprocess (0 = default)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *count <= 0 {
		*count = 1
	}
	cmdArgs := []string{
		"test",
		"./internal/indexer",
		"./internal/store",
		"./internal/mcp",
		"-v",
		"-run", "^$",
		"-bench", ".",
		"-benchmem",
		"-count", strconv.Itoa(*count),
		"-benchtime", *benchtime,
	}
	cmd := exec.CommandContext(ctx, "go", cmdArgs...)
	env := append([]string(nil), os.Environ()...)
	gocachePath, err := filepath.Abs(filepath.Join(config.RepoArtifactsDir, "gocache"))
	if err != nil {
		return err
	}
	if err := os.MkdirAll(gocachePath, 0o755); err != nil {
		return err
	}
	env = append(env, "GOCACHE="+gocachePath)
	benchEnv := map[string]string{}
	if *files > 0 {
		v := strconv.Itoa(*files)
		env = append(env, "CODEGRAPH_BENCH_FILES="+v)
		benchEnv["CODEGRAPH_BENCH_FILES"] = v
	} else if v := strings.TrimSpace(os.Getenv("CODEGRAPH_BENCH_FILES")); v != "" {
		benchEnv["CODEGRAPH_BENCH_FILES"] = v
	}
	if v := strings.TrimSpace(*sqliteProfile); v != "" {
		env = append(env, "CODEGRAPH_BENCH_SQLITE_PROFILE="+v)
		benchEnv["CODEGRAPH_BENCH_SQLITE_PROFILE"] = v
	} else if v := strings.TrimSpace(os.Getenv("CODEGRAPH_BENCH_SQLITE_PROFILE")); v != "" {
		benchEnv["CODEGRAPH_BENCH_SQLITE_PROFILE"] = v
	}
	if *gomaxprocs > 0 {
		v := strconv.Itoa(*gomaxprocs)
		env = append(env, "GOMAXPROCS="+v)
		benchEnv["GOMAXPROCS"] = v
	} else if v := strings.TrimSpace(os.Getenv("GOMAXPROCS")); v != "" {
		benchEnv["GOMAXPROCS"] = v
	}
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	benchCtx := extractBenchmarkContext(string(out))
	cwd, _ := os.Getwd()
	result := map[string]any{
		"command":       append([]string{"go"}, cmdArgs...),
		"count":         *count,
		"benchtime":     *benchtime,
		"go_version":    runtime.Version(),
		"goos":          runtime.GOOS,
		"goarch":        runtime.GOARCH,
		"num_cpu":       runtime.NumCPU(),
		"cwd":           cwd,
		"sqlite_driver": store.SQLiteDriverName(),
		"env":           benchEnv,
		"bench_ctx":     benchCtx,
		"output":        string(out),
	}
	if err != nil {
		result["ok"] = false
		result["error"] = err.Error()
		return writeJSON(stdout, result)
	}
	parsed := parseBenchmarkMetrics(string(out))
	result["benchmarks"] = parsed
	paths, pathErr := platform.DefaultPaths()
	if pathErr == nil {
		baselinePath := filepath.Join(paths.CacheDir, "bench_baseline.json")
		result["baseline_path"] = baselinePath
		var baseline benchmarkBaseline
		if data, readErr := os.ReadFile(baselinePath); readErr == nil {
			if unmarshalErr := json.Unmarshal(data, &baseline); unmarshalErr == nil && len(baseline.Benchmarks) > 0 {
				deltas := map[string]any{}
				for name, current := range parsed {
					base, ok := baseline.Benchmarks[name]
					if !ok {
						continue
					}
					deltas[name] = computeMetricDelta(current, base)
				}
				if len(deltas) > 0 {
					result["delta_vs_baseline"] = deltas
				}
				result["baseline_created_at"] = baseline.CreatedAt
			}
		}
		if *saveBaseline {
			if mkdirErr := os.MkdirAll(filepath.Dir(baselinePath), 0o755); mkdirErr == nil {
				gomaxLabel := benchEnv["GOMAXPROCS"]
				if gomaxLabel == "" {
					gomaxLabel = "default"
				}
				payload := benchmarkBaseline{
					CreatedAt:  time.Now().UTC().Format(time.RFC3339),
					Command:    append([]string{"go"}, cmdArgs...),
					Count:      *count,
					Benchtime:  *benchtime,
					GoVersion:  runtime.Version(),
					GOOS:       runtime.GOOS,
					GOARCH:     runtime.GOARCH,
					GOMAXPROCS: gomaxLabel,
					NumCPU:     runtime.NumCPU(),
					CWD:        cwd,
					SQLite:     store.SQLiteDriverName(),
					BenchCtx:   benchCtx,
					Env:        benchEnv,
					Benchmarks: parsed,
				}
				if data, marshalErr := json.MarshalIndent(payload, "", "  "); marshalErr == nil {
					if writeErr := os.WriteFile(baselinePath, append(data, '\n'), 0o644); writeErr == nil {
						result["baseline_saved"] = true
					}
				}
			}
		}
	}
	result["ok"] = true
	return writeJSON(stdout, result)
}

func validateConfig(cfg config.Config) []string {
	var issues []string
	switch strings.ToLower(strings.TrimSpace(cfg.DBPerformanceProfile)) {
	case "balanced", "durable", "fast":
	default:
		issues = append(issues, "db_performance_profile must be one of: balanced, durable, fast")
	}
	if strings.TrimSpace(cfg.DBDir) == "" {
		issues = append(issues, "db_dir must not be empty")
	}
	if strings.TrimSpace(cfg.CacheDir) == "" {
		issues = append(issues, "cache_dir must not be empty")
	}
	if cfg.WatchDebounce < 0 {
		issues = append(issues, "watch_debounce must be >= 0")
	}
	return issues
}

func runInstall(stdout io.Writer, args []string) error {
	fs := flag.NewFlagSet("install", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	toolModeFlag := fs.String("tool-mode", "", "MCP tool surface to configure: full (default) or gateway")
	if err := fs.Parse(args); err != nil {
		return err
	}
	// Same contract as serve: an unknown mode stops the install rather than
	// writing a client config that means something the user did not ask for.
	toolMode, err := mcp.ParseToolMode(*toolModeFlag)
	if err != nil {
		return err
	}
	cfg, err := config.Default()
	if err != nil {
		return err
	}
	paths, err := platform.DefaultPaths()
	if err != nil {
		return err
	}
	for _, dir := range []string{paths.ConfigDir, paths.DataDir, cfg.DBDir, paths.CacheDir} {
		if config.IsRepoDBDir(dir) {
			continue
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		testFile := filepath.Join(dir, ".write-test")
		if err := os.WriteFile(testFile, []byte("ok"), 0o644); err != nil {
			return fmt.Errorf("directory not writable: %s: %w", dir, err)
		}
		_ = os.Remove(testFile)
	}
	configPath, created, err := config.SaveIfMissing(cfg)
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "%s install complete\n\n", appname.BinaryName)
	fmt.Fprintf(stdout, "config: %s\n", configPath)
	if created {
		fmt.Fprintln(stdout, "default config: created")
	} else {
		fmt.Fprintln(stdout, "default config: already present")
	}

	// Auto-configure MCP for detected AI tools.
	fmt.Fprintln(stdout)
	fmt.Fprintln(stdout, "Auto-configuring MCP for detected AI tools:")
	if toolMode == mcp.ToolModeGateway {
		fmt.Fprintf(stdout, "  tool surface: %s\n", mcp.ToolModeGateway)
	}
	configured := autoConfigureMCP(stdout, toolMode)
	if configured > 0 {
		fmt.Fprintf(stdout, "\n%d tool(s) auto-configured.\n", configured)
	}

	// Print Claude Code permissions snippet.
	fmt.Fprintln(stdout)
	fmt.Fprintln(stdout, "Claude Code permissions snippet (add to .claude/settings.json):")
	fmt.Fprintln(stdout, `{
  "permissions": {
    "allow": [
      "mcp__codegraph__*"
    ]
  }
}`)

	// Always print manual snippets as a fallback / reference.
	// The snippets quote the same argv autoConfigureMCP wrote, so a user who pastes
	// one by hand gets the mode they asked to install.
	launchArgs := serveArgs(toolMode)
	quotedArgs := make([]string, 0, len(launchArgs))
	for _, arg := range launchArgs {
		quotedArgs = append(quotedArgs, fmt.Sprintf("%q", arg))
	}
	argList := strings.Join(quotedArgs, ", ")
	codexSnippet := fmt.Sprintf("[mcp_servers.codegraph]\ncommand = %q\nargs = [%s]\nstartup_timeout_sec = 60", appname.BinaryName, argList)
	clientSnippet := fmt.Sprintf(`{"mcpServers":{"codegraph":{"command":%q,"args":[%s]}}}`, appname.BinaryName, strings.Join(quotedArgs, ","))
	fmt.Fprintln(stdout)
	fmt.Fprintln(stdout, "Manual MCP snippets (if auto-configure did not apply):")
	fmt.Fprintln(stdout)
	fmt.Fprintln(stdout, "Codex MCP snippet:")
	fmt.Fprintln(stdout, codexSnippet)
	for _, label := range []string{"Gemini CLI", "Claude/Desktop", "Cursor", "Windsurf"} {
		fmt.Fprintln(stdout)
		fmt.Fprintf(stdout, "%s MCP snippet:\n", label)
		fmt.Fprintln(stdout, clientSnippet)
	}
	fmt.Fprintln(stdout)
	fmt.Fprintf(stdout, "If `%s` is not found after `go install`, your Go bin directory is probably not on PATH.\n", appname.BinaryName)
	fmt.Fprintln(stdout, "Check expected Go bin locations:")
	for _, dir := range gotool.BinPathHints() {
		fmt.Fprintf(stdout, "  - %s\n", dir)
	}
	fmt.Fprintf(stdout, "Then reopen your shell and verify: %s\n", gotool.VerifyCommandHint(appname.BinaryName))
	return nil
}

func runIndex(ctx context.Context, cfg config.Config, stdout io.Writer, cmdName string, args []string, update bool) error {
	repoRootCandidate, jsonl, force, rebuild, noHistory, err := parseIndexArgs(args)
	if err != nil {
		return err
	}
	repoRoot, err := config.ResolveRepoRoot(repoRootCandidate, "")
	if err != nil {
		return err
	}
	canonical, err := store.CanonicalRepoPath(repoRoot)
	if err != nil {
		return err
	}
	removedDBFiles := []string{}
	if rebuild {
		paths, pathErr := repoDBCompatibilityPaths(cfg, repoRoot, canonical)
		if pathErr != nil {
			return pathErr
		}
		releases := make([]func(), 0, len(paths))
		defer func() {
			for i := len(releases) - 1; i >= 0; i-- {
				releases[i]()
			}
		}()
		for _, path := range paths {
			var release func()
			ctx, release, err = store.AcquireRepositoryScan(ctx, path, canonical)
			if err != nil {
				return err
			}
			releases = append(releases, release)
		}
		for _, path := range paths {
			live, err := store.WatcherActive(path)
			if err != nil {
				return err
			}
			if live {
				return fmt.Errorf("rebuild refused: %w; stop `codegraph watch` for this repository and retry", store.ErrWatcherActive)
			}
		}
		removedDBFiles, err = removeRepoDBFiles(cfg, repoRoot, canonical)
		if err != nil {
			return err
		}
	}
	app, repo, repoID, err := openApp(ctx, cfg, repoRoot)
	if err != nil {
		return err
	}
	defer app.Close()
	_ = repo
	opts := indexer.Options{RepoRoot: repo.RootPath, Force: force || rebuild, NoHistory: noHistory}
	var summary store.ScanSummary
	if update {
		opts.ScanKind = "update"
		summary, err = app.Indexer.Update(ctx, opts)
	} else {
		opts.ScanKind = "index"
		summary, err = app.Indexer.Index(ctx, opts)
	}
	if err != nil {
		return err
	}
	summary.Rebuild = rebuild
	summary.RemovedDBFiles = removedDBFiles
	stats, err := app.Query.Stats(ctx, repoID)
	if err != nil {
		return err
	}
	if jsonl {
		scanKind := map[bool]string{true: "update", false: "index"}[update]
		envelope := func(eventType string) map[string]any {
			return map[string]any{
				"type":      eventType,
				"repo_root": repo.RootPath,
				"repo_id":   summary.RepoID,
				"scan_id":   summary.ScanID,
			}
		}
		stripEnvelopeKeys := func(v any, keys ...string) (map[string]any, error) {
			skip := make(map[string]struct{}, len(keys))
			for _, k := range keys {
				skip[k] = struct{}{}
			}
			rv := reflect.ValueOf(v)
			for rv.Kind() == reflect.Pointer {
				if rv.IsNil() {
					return map[string]any{}, nil
				}
				rv = rv.Elem()
			}
			if rv.Kind() != reflect.Struct {
				return nil, fmt.Errorf("stripEnvelopeKeys: expected struct, got %s", rv.Kind())
			}
			rt := rv.Type()
			out := make(map[string]any, rt.NumField())
			for i := 0; i < rt.NumField(); i++ {
				sf := rt.Field(i)
				if !sf.IsExported() {
					continue
				}
				name := sf.Name
				omitempty := false
				if tag := sf.Tag.Get("json"); tag != "" {
					parts := strings.Split(tag, ",")
					if parts[0] == "-" {
						continue
					}
					if parts[0] != "" {
						name = parts[0]
					}
					for _, opt := range parts[1:] {
						if opt == "omitempty" {
							omitempty = true
						}
					}
				}
				if _, drop := skip[name]; drop {
					continue
				}
				fv := rv.Field(i)
				if omitempty && isJSONEmpty(fv) {
					continue
				}
				out[name] = fv.Interface()
			}
			return out, nil
		}
		ev := envelope("scan_summary")
		ev["command"] = scanKind
		ev["scan_kind"] = scanKind
		summaryData, err := stripEnvelopeKeys(summary, "repo_id", "scan_id")
		if err != nil {
			return err
		}
		ev["data"] = summaryData
		if err := writeJSONL(stdout, ev); err != nil {
			return err
		}
		ev = envelope("scan_phases")
		ev["data"] = map[string]any{
			"existing_load_ms":  summary.ExistingLoadMS,
			"walk_ms":           summary.WalkMS,
			"process_wall_ms":   summary.ProcessWallMS,
			"task_ms":           summary.TaskMS,
			"task_other_ms":     summary.TaskOtherMS,
			"parse_ms":          summary.ParseMS,
			"read_ms":           summary.ReadMS,
			"hash_ms":           summary.HashMS,
			"write_ms":          summary.WriteMS,
			"write_metadata_ms": summary.WriteMetadataMS,
			"write_replace_ms":  summary.WriteReplaceMS,
			"embed_ms":          summary.EmbedMS,
			"mark_missing_ms":   summary.MarkMissingMS,
			"resolve_ms":        summary.ResolveMS,
			"duration_ms":       summary.DurationMS,
		}
		if err := writeJSONL(stdout, ev); err != nil {
			return err
		}
		ev = envelope("scan_stats")
		statsData, err := stripEnvelopeKeys(stats, "repo_root", "repo_id")
		if err != nil {
			return err
		}
		ev["data"] = statsData
		return writeJSONL(stdout, ev)
	}
	return writeJSON(stdout, map[string]any{"summary": summary, "stats": stats})
}

// runInit performs one explicit index pass and reports its resulting graph.
func runInit(ctx context.Context, cfg config.Config, stdout io.Writer, args []string) error {
	if len(args) > 1 {
		return fmt.Errorf("init accepts at most one repo path")
	}
	repoRootCandidate := ""
	if len(args) == 1 {
		repoRootCandidate = args[0]
	}
	repoRoot, err := config.ResolveRepoRoot(repoRootCandidate, "")
	if err != nil {
		return err
	}
	canonical, err := store.CanonicalRepoPath(repoRoot)
	if err != nil {
		return err
	}
	app, repo, repoID, err := openApp(ctx, cfg, canonical)
	if err != nil {
		return err
	}
	defer app.Close()
	summary, err := app.Indexer.Index(ctx, indexer.Options{RepoRoot: repo.RootPath, ScanKind: "index"})
	if err != nil {
		return err
	}
	stats, err := app.Query.Stats(ctx, repoID)
	if err != nil {
		return err
	}
	capability, err := app.Store.GraphCapability(ctx, repoID)
	if err != nil {
		return err
	}
	return writeJSON(stdout, map[string]any{
		"repo_root":  repo.RootPath,
		"summary":    summary,
		"stats":      stats,
		"capability": capability,
	})
}

type indexSmokeRun struct {
	Run      int            `json:"run"`
	ScanKind string         `json:"scan_kind"`
	Force    bool           `json:"force"`
	Summary  map[string]any `json:"summary"`
	Stats    map[string]any `json:"stats,omitempty"`
	RepoRoot string         `json:"repo_root"`
	Context  map[string]any `json:"context"`
}

type indexSmokeBaseline struct {
	CreatedAt string         `json:"created_at"`
	Command   []string       `json:"command"`
	Context   map[string]any `json:"context"`
	Median    map[string]any `json:"median"`
}

func runIndexSmoke(ctx context.Context, cfg config.Config, stdout io.Writer, cmdName string, args []string) error {
	fs := flag.NewFlagSet(cmdName, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	mode := fs.String("mode", "index", "scan mode: index|update")
	runs := fs.Int("runs", 3, "number of measured runs")
	warmup := fs.Int("warmup", 0, "number of warmup runs (not reported)")
	force := fs.Bool("force", false, "re-index files even if unchanged")
	profile := fs.String("profile", "", "SQLite performance profile: balanced|durable|fast (default from config)")
	gomaxprocs := fs.Int("gomaxprocs", 0, "set GOMAXPROCS for this process (0 = leave unchanged)")
	baselinePath := fs.String("baseline", "", "read/write baseline JSON (optional)")
	saveBaseline := fs.Bool("save-baseline", true, "write baseline JSON")
	prettyJSON := fs.Bool("json", false, "pretty JSON output instead of jsonl")
	repoRootArg := ""
	parseArgs := args
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		repoRootArg = args[0]
		parseArgs = args[1:]
	}
	if err := fs.Parse(parseArgs); err != nil {
		return err
	}
	repoRoot := strings.TrimSpace(repoRootArg)
	if repoRoot == "" && fs.NArg() > 0 {
		repoRoot = strings.TrimSpace(fs.Arg(0))
	}
	if repoRoot == "" {
		return fmt.Errorf("usage: %s %s <repo-path>", appname.BinaryName, cmdName)
	}
	if *runs < 1 {
		return fmt.Errorf("--runs must be >= 1")
	}
	if *warmup < 0 {
		return fmt.Errorf("--warmup must be >= 0")
	}
	if *gomaxprocs > 0 {
		runtime.GOMAXPROCS(*gomaxprocs)
	}
	scanKind := strings.ToLower(strings.TrimSpace(*mode))
	if scanKind == "" {
		scanKind = "index"
	}
	switch scanKind {
	case "index", "update":
	default:
		return fmt.Errorf("--mode must be one of: index, update")
	}
	effectiveProfile := strings.TrimSpace(*profile)
	if effectiveProfile == "" {
		effectiveProfile = cfg.DBPerformanceProfile
	}

	repoCanonical, err := store.CanonicalRepoPath(repoRoot)
	if err != nil {
		return err
	}
	repoAbs := repoCanonical

	var base *indexSmokeBaseline
	if p := strings.TrimSpace(*baselinePath); p != "" {
		data, err := os.ReadFile(p)
		if errors.Is(err, os.ErrNotExist) {
			// Baseline is optional.
		} else if err != nil {
			return fmt.Errorf("read baseline %s: %w", p, err)
		} else {
			var decoded indexSmokeBaseline
			if err := json.Unmarshal(data, &decoded); err != nil {
				return fmt.Errorf("decode baseline %s: %w", p, err)
			}
			base = &decoded
		}
	}

	ctxFields := map[string]any{
		"go_version": runtime.Version(),
		"goos":       runtime.GOOS,
		"goarch":     runtime.GOARCH,
		"gomaxprocs": runtime.GOMAXPROCS(0),
		"num_cpu":    runtime.NumCPU(),
		"sqlite":     store.SQLiteDriverName(),
		"db_profile": effectiveProfile,
	}

	compactSummary := func(summary store.ScanSummary) map[string]any {
		out := map[string]any{
			"files_seen":      summary.FilesSeen,
			"files_indexed":   summary.FilesIndexed,
			"files_changed":   summary.FilesChanged,
			"files_deleted":   summary.FilesDeleted,
			"process_wall_ms": summary.ProcessWallMS,
			"task_ms":         summary.TaskMS,
			"task_other_ms":   summary.TaskOtherMS,
			"write_ms":        summary.WriteMS,
			"resolve_ms":      summary.ResolveMS,
			"duration_ms":     summary.DurationMS,
			"resolve_mode":    summary.ResolveMode,
			"write_flush_total": summary.WriteMarkSeenFlushes +
				summary.WriteTouchFlushes +
				summary.WriteParseFailedFlushes +
				summary.WriteReplaceFlushes,
		}
		if len(summary.ResolverPolicyLanguages) > 0 {
			out["resolver_policy_languages"] = summary.ResolverPolicyLanguages
			out["resolver_policy_ms"] = summary.ResolverPolicyMS
		}
		if summary.WriteStats != nil {
			out["write_tx_count"] = summary.WriteStats.TxCount
			out["total_exec_statements"] = summary.WriteStats.TotalExecStatements
			out["edge_source_dropped_unattributable"] = summary.WriteStats.EdgeSourceDroppedUnattributable
			out["edge_source_fallback_attributed"] = summary.WriteStats.EdgeSourceFallbackAttributed
		}
		return out
	}

	writeJSONLEvent := func(eventType string, data any) error {
		if *prettyJSON {
			return writeJSON(stdout, data)
		}
		return writeJSONL(stdout, map[string]any{
			"type":      eventType,
			"repo_root": repoAbs,
			"data":      data,
		})
	}

	makeApp := func(dbPath string) (*App, graphRepo, int64, error) {
		s, err := store.OpenWithOptions(dbPath, store.OpenOptions{PerformanceProfile: effectiveProfile})
		if err != nil {
			return nil, graphRepo{}, 0, err
		}
		registry := newDefaultRegistry()
		repoCfg, err := config.LoadRepo(repoCanonical)
		if err != nil {
			_ = s.Close()
			return nil, graphRepo{}, 0, fmt.Errorf("load repo config %s: %w", config.RepoConfigPath(repoCanonical), err)
		}
		embedder := newEmbedder(repoCfg.Embedding)
		idx := indexer.New(s, registry, embedder)
		repo, err := s.UpsertRepo(ctx, repoCanonical)
		if err != nil {
			_ = s.Close()
			return nil, graphRepo{}, 0, err
		}
		return &App{Store: s, Indexer: idx, Query: query.New(s, embedder)}, graphRepo{ID: repo.ID, RootPath: repo.RootPath}, repo.ID, nil
	}

	tmpDir, err := os.MkdirTemp("", "codegraph-index-smoke-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmpDir)
	dbPath := filepath.Join(tmpDir, "smoke.sqlite")
	resetSmokeDB := func() error {
		if err := os.RemoveAll(dbPath); err != nil {
			return fmt.Errorf("remove smoke db %s: %w", dbPath, err)
		}
		return nil
	}

	median := func(vals []int64) int64 {
		if len(vals) == 0 {
			return 0
		}
		cp := append([]int64(nil), vals...)
		sort.Slice(cp, func(i, j int) bool { return cp[i] < cp[j] })
		mid := len(cp) / 2
		if len(cp)%2 == 1 {
			return cp[mid]
		}
		return (cp[mid-1] + cp[mid]) / 2
	}
	medianInt := func(vals []int) int {
		if len(vals) == 0 {
			return 0
		}
		cp := append([]int(nil), vals...)
		sort.Ints(cp)
		mid := len(cp) / 2
		if len(cp)%2 == 1 {
			return cp[mid]
		}
		return (cp[mid-1] + cp[mid]) / 2
	}

	type sample struct {
		wallMS  int64
		taskMS  int64
		otherMS int64
		writeMS int64
		resMS   int64
		exec    int
		tx      int
		flush   int
	}
	var samples []sample

	stripStats := func(v any) (map[string]any, error) {
		b, err := json.Marshal(v)
		if err != nil {
			return nil, err
		}
		var out map[string]any
		if err := json.Unmarshal(b, &out); err != nil {
			return nil, err
		}
		delete(out, "repo_root")
		delete(out, "repo_id")
		return out, nil
	}

	runOne := func(update bool) (store.ScanSummary, map[string]any, error) {
		app, repo, repoID, err := makeApp(dbPath)
		if err != nil {
			return store.ScanSummary{}, nil, err
		}
		defer app.Close()
		opts := indexer.Options{
			RepoRoot: repo.RootPath,
			Force:    *force,
			ScanKind: map[bool]string{true: "update", false: "index"}[update],
		}
		var summary store.ScanSummary
		if update {
			summary, err = app.Indexer.Update(ctx, opts)
		} else {
			summary, err = app.Indexer.Index(ctx, opts)
		}
		if err != nil {
			return store.ScanSummary{}, nil, err
		}
		stats, err := app.Query.Stats(ctx, repoID)
		if err != nil {
			return store.ScanSummary{}, nil, err
		}
		statsData, err := stripStats(stats)
		if err != nil {
			return store.ScanSummary{}, nil, err
		}
		return summary, statsData, nil
	}

	// Ensure update-mode timings are "update" (db already exists).
	if scanKind == "update" {
		if err := resetSmokeDB(); err != nil {
			return err
		}
		if _, _, err := runOne(false); err != nil {
			return err
		}
	}
	for i := 0; i < *warmup; i++ {
		if scanKind == "index" {
			if err := resetSmokeDB(); err != nil {
				return err
			}
		}
		if _, _, err := runOne(scanKind == "update"); err != nil {
			return err
		}
	}
	for i := 0; i < *runs; i++ {
		if scanKind == "index" {
			if err := resetSmokeDB(); err != nil {
				return err
			}
		}
		summary, statsData, err := runOne(scanKind == "update")
		if err != nil {
			return err
		}
		ev := indexSmokeRun{
			Run:      i + 1,
			ScanKind: scanKind,
			Force:    *force,
			Summary:  compactSummary(summary),
			Stats:    statsData,
			RepoRoot: repoAbs,
			Context:  ctxFields,
		}
		if err := writeJSONLEvent("index_smoke_run", ev); err != nil {
			return err
		}
		var exec, tx int
		if summary.WriteStats != nil {
			exec = summary.WriteStats.TotalExecStatements
			tx = summary.WriteStats.TxCount
		}
		samples = append(samples, sample{
			wallMS:  summary.ProcessWallMS,
			taskMS:  summary.TaskMS,
			otherMS: summary.TaskOtherMS,
			writeMS: summary.WriteMS,
			resMS:   summary.ResolveMS,
			exec:    exec,
			tx:      tx,
			flush: summary.WriteMarkSeenFlushes +
				summary.WriteTouchFlushes +
				summary.WriteParseFailedFlushes +
				summary.WriteReplaceFlushes,
		})
	}

	var walls, tasks, others, writes, resolves []int64
	var execs, txs, flushes []int
	for _, s := range samples {
		walls = append(walls, s.wallMS)
		tasks = append(tasks, s.taskMS)
		others = append(others, s.otherMS)
		writes = append(writes, s.writeMS)
		resolves = append(resolves, s.resMS)
		execs = append(execs, s.exec)
		txs = append(txs, s.tx)
		flushes = append(flushes, s.flush)
	}
	medianFields := map[string]any{
		"process_wall_ms":       median(walls),
		"task_ms":               median(tasks),
		"task_other_ms":         median(others),
		"write_ms":              median(writes),
		"resolve_ms":            median(resolves),
		"total_exec_statements": medianInt(execs),
		"write_tx_count":        medianInt(txs),
		"write_flush_total":     medianInt(flushes),
	}
	final := map[string]any{
		"ok":      true,
		"context": ctxFields,
		"median":  medianFields,
	}
	if base != nil && base.Median != nil {
		delta := map[string]any{}
		for _, k := range []string{"process_wall_ms", "task_ms", "task_other_ms", "write_ms", "resolve_ms", "total_exec_statements"} {
			cur, ok1 := medianFields[k]
			baseV, ok2 := base.Median[k]
			if ok1 && ok2 {
				delta[k] = map[string]any{"current": cur, "baseline": baseV}
			}
		}
		if len(delta) > 0 {
			final["delta_vs_baseline"] = delta
			final["baseline_created_at"] = base.CreatedAt
		}
	}
	if p := strings.TrimSpace(*baselinePath); p != "" && *saveBaseline {
		payload := indexSmokeBaseline{
			CreatedAt: time.Now().UTC().Format(time.RFC3339),
			Command:   append([]string{appname.BinaryName, cmdName}, args...),
			Context:   ctxFields,
			Median:    medianFields,
		}
		data, err := json.MarshalIndent(payload, "", "  ")
		if err != nil {
			return fmt.Errorf("encode baseline %s: %w", p, err)
		}
		dir := filepath.Dir(p)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("mkdir baseline dir %s: %w", dir, err)
		}
		if err := os.WriteFile(p, append(data, '\n'), 0o644); err != nil {
			return fmt.Errorf("write baseline %s: %w", p, err)
		}
	}
	return writeJSONLEvent("index_smoke_summary", final)
}

func runStats(ctx context.Context, cfg config.Config, stdout io.Writer, args []string) error {
	fs := flag.NewFlagSet("stats", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	repoRootFlag := fs.String("repo-root", "", "repository root")
	if err := fs.Parse(args); err != nil {
		return err
	}
	repoRootCandidate := strings.TrimSpace(*repoRootFlag)
	if repoRootCandidate == "" && fs.NArg() > 0 {
		repoRootCandidate = fs.Arg(0)
	}
	repoRoot, err := config.ResolveRepoRoot(repoRootCandidate, "")
	if err != nil {
		return err
	}
	app, _, repoID, err := openExistingApp(ctx, cfg, repoRoot)
	if err != nil {
		return err
	}
	defer app.Close()
	stats, err := app.Query.Stats(ctx, repoID)
	if err != nil {
		return err
	}
	freshness, err := app.Store.FreshnessStatus(ctx, repoID)
	if err != nil {
		return err
	}
	stats.Freshness = &freshness
	return writeJSON(stdout, stats)
}

// runRecoverScans records as failed every scan row left running by a process
// that no longer holds the scan lock. It refuses, changing nothing, while any
// scan of the repository is still running.
func runRecoverScans(ctx context.Context, cfg config.Config, stdout io.Writer, args []string) error {
	fs := flag.NewFlagSet("recover-scans", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	repoRootFlag := fs.String("repo-root", "", "repository root")
	if err := fs.Parse(args); err != nil {
		return err
	}
	repoRootCandidate := strings.TrimSpace(*repoRootFlag)
	if repoRootCandidate == "" && fs.NArg() > 0 {
		repoRootCandidate = fs.Arg(0)
	}
	repoRoot, err := config.ResolveRepoRoot(repoRootCandidate, "")
	if err != nil {
		return err
	}
	canonical, err := store.CanonicalRepoPath(repoRoot)
	if err != nil {
		return err
	}
	// Look the database up without dbPathForRepo, which creates its parent
	// directory: a refusal must leave the repository untouched.
	dbPath, err := existingRepoDBPath(cfg, repoRoot, canonical)
	if err != nil {
		return err
	}
	if dbPath == "" {
		return fmt.Errorf("repository %s is not indexed", repoRoot)
	}
	s, err := store.OpenExistingWithOptions(dbPath, store.OpenOptions{PerformanceProfile: cfg.DBPerformanceProfile}, repoRoot)
	if err != nil {
		return err
	}
	defer s.Close()
	ids, err := s.RecoverAbandonedScans(ctx)
	if err != nil {
		return err
	}
	if ids == nil {
		ids = []int64{}
	}
	return writeJSON(stdout, map[string]any{"recovered_scans": ids, "status": "failed"})
}

// cliProjection adapts the store to the rendering layer's contracts, the same
// way the MCP server does. Both surfaces render through one projector, so a
// level means the same thing whichever one asked for it.
type cliProjection struct {
	store  *store.Store
	repoID int64
}

func (a cliProjection) SymbolMembers(ctx context.Context, refs []detail.MemberRef) (map[int64][]graph.Symbol, error) {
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

func (a cliProjection) FileStates(ctx context.Context, paths []string) (map[string]detail.FileState, error) {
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

// splitFlagArgs separates flag arguments from positional ones, so that a flag
// works wherever it is written.
//
// Go's flag package stops at the first non-flag argument, which meant
// `find_symbol . Foo --detail card` -- the shape every help example implies --
// silently dropped the flag and printed a different payload than the one asked
// for. Splitting first fixes that for every flag on these commands.
//
// A token that looks like a flag but is not one this command defines stays a
// positional, which is what it already was before the split: a query may
// legitimately begin with `-`, and turning that into an error would break
// invocations that work today. Everything after `--` is positional.
func splitFlagArgs(fs *flag.FlagSet, args []string) (flagArgs, positional []string) {
	defined := map[string]*flag.Flag{}
	fs.VisitAll(func(f *flag.Flag) { defined[f.Name] = f })

	isBool := func(f *flag.Flag) bool {
		boolFlag, ok := f.Value.(interface{ IsBoolFlag() bool })
		return ok && boolFlag.IsBoolFlag()
	}

	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			positional = append(positional, args[i+1:]...)
			return flagArgs, positional
		}
		if !strings.HasPrefix(arg, "-") || arg == "-" {
			positional = append(positional, arg)
			continue
		}
		name, _, hasInline := strings.Cut(strings.TrimLeft(arg, "-"), "=")
		f, ok := defined[name]
		if !ok {
			positional = append(positional, arg)
			continue
		}
		flagArgs = append(flagArgs, arg)
		// A non-boolean flag written without `=` takes the next token as its
		// value, and that token must travel with it rather than being read as a
		// positional.
		if !hasInline && !isBool(f) && i+1 < len(args) {
			i++
			flagArgs = append(flagArgs, args[i])
		}
	}
	return flagArgs, positional
}

// checkQueryBounds applies internal/limits to the shared query flags. The
// message names the flag and the range rather than clamping, so a script that
// asks for more than CodeGraph will return is told, not quietly trimmed.
func checkQueryBounds(limit, offset, depth int, detailFlag string) error {
	// An unset --detail means the CLI's own legacy record, which is card-shaped
	// for sizing purposes; a set one is validated later by detail.Parse.
	level := strings.TrimSpace(detailFlag)
	maxRows := limits.MaxPageForDetail(level)
	if limit < 0 || limit > maxRows {
		// Name the detail level only when the caller chose one; otherwise the
		// message would blame an empty string for the ceiling.
		because := ""
		if level != "" {
			because = fmt.Sprintf(" for --detail %s", level)
		}
		return fmt.Errorf("--limit must be between 0 and %d%s (0 uses the command default)", maxRows, because)
	}
	if offset < 0 {
		return fmt.Errorf("--offset must be 0 or more")
	}
	if depth < 0 || depth > limits.MaxDepth {
		return fmt.Errorf("--depth must be between 0 and %d", limits.MaxDepth)
	}
	return nil
}

func runQueryCommand(ctx context.Context, cfg config.Config, stdout io.Writer, queryKind, cmdName string, args []string) error {
	fs := flag.NewFlagSet(cmdName, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	repoRootFlag := fs.String("repo-root", "", "repository root")
	queryFlag := fs.String("query", "", "query text")
	exact := fs.Bool("exact", false, "match symbol name exactly (find_symbol)")
	depth := fs.Int("depth", 2, "impact depth")
	limit := fs.Int("limit", 20, "result limit")
	offset := fs.Int("offset", 0, "result offset")
	detailFlag := fs.String("detail", "", "detail level for symbol records: "+strings.Join(detail.Names(), "|")+" (default: every indexed field, no source)")
	var symbols stringListFlag
	var files stringListFlag
	fs.Var(&symbols, "symbol", "symbol name (repeatable)")
	fs.Var(&files, "file", "file path (repeatable)")
	flagArgs, positional := splitFlagArgs(fs, args)
	if err := fs.Parse(flagArgs); err != nil {
		return err
	}
	limitSet := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "limit" {
			limitSet = true
		}
	})
	// The same bounds the MCP tools enforce, in the same words: a query asked
	// for on the command line and through an agent is one query, and its answer
	// should not be a different size depending on which one asked.
	if err := checkQueryBounds(*limit, *offset, *depth, *detailFlag); err != nil {
		return err
	}

	repoRootCandidate := strings.TrimSpace(*repoRootFlag)
	queryValue := *queryFlag
	symbol := ""
	rest := positional
	if repoRootCandidate == "" && len(rest) > 0 {
		repoRootCandidate = rest[0]
		rest = rest[1:]
	}
	if queryValue == "" && len(rest) > 0 {
		queryValue = rest[0]
	}
	if symbol == "" && len(symbols) > 0 {
		symbol = symbols[0]
	}
	if queryValue == "" {
		queryValue = symbol
	}
	if symbol == "" && queryValue != "" {
		symbol = queryValue
	}

	repoRoot, err := config.ResolveRepoRoot(repoRootCandidate, "")
	if err != nil {
		return err
	}
	app, repo, repoID, err := openExistingApp(ctx, cfg, repoRoot)
	if err != nil {
		return err
	}
	defer app.Close()

	// The CLI's default is deliberately not the MCP default. `codegraph
	// find-symbol` is a human- and script-facing command whose JSON has always
	// carried every indexed field, so omitting --detail keeps that shape byte
	// for byte. Passing --detail opts into the same four-level projection the
	// MCP tools use, with identical semantics at each level.
	//
	// project is nil when the flag is absent, which is how the two paths stay
	// distinguishable without a second "legacy" level in the vocabulary.
	// Presence is decided by whether the flag was set, not by its value, so
	// `--detail ""` means the same here as it does over MCP: the default level.
	detailSet := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "detail" {
			detailSet = true
		}
	})
	var project func([]graph.Symbol) any
	if detailSet {
		level, err := detail.Parse(*detailFlag, detail.Card)
		if err != nil {
			return err
		}
		adapter := cliProjection{store: app.Store, repoID: repoID}
		project = func(items []graph.Symbol) any {
			return detail.NewProjector(level, repo.RootPath, adapter, adapter).Symbols(ctx, items)
		}
	}
	emit := func(key string, items []graph.Symbol) error {
		if items == nil {
			items = []graph.Symbol{}
		}
		var payload any = items
		if project != nil {
			payload = project(items)
		}
		return writeJSON(stdout, map[string]any{
			key:     payload,
			"count": len(items),
		})
	}

	switch queryKind {
	case "find-symbol":
		if queryValue == "" {
			return fmt.Errorf("usage: %s %s <repo-path> <query> [--limit N] [--offset N]", appname.BinaryName, cmdName)
		}
		var (
			items []graph.Symbol
			err   error
		)
		if *exact {
			result, resultErr := app.Query.FindSymbolExactResult(ctx, repoID, queryValue, *limit, *offset)
			items, err = result.Matches, resultErr
			if err == nil {
				payload := map[string]any{"matches": items, "matched": result.Matched, "count": len(items)}
				if project != nil {
					payload["matches"] = project(items)
				}
				return writeJSON(stdout, payload)
			}
		} else {
			result, resultErr := app.Query.SearchSymbolsResult(ctx, repoID, queryValue, *limit, *offset)
			items, err = result.Matches, resultErr
			if err == nil {
				payload := map[string]any{"matches": items, "matched": result.Matched, "count": len(items)}
				if project != nil {
					payload["matches"] = project(items)
				}
				return writeJSON(stdout, payload)
			}
		}
		if err != nil {
			return err
		}
		return emit("matches", items)
	case "search":
		if queryValue == "" {
			return fmt.Errorf("usage: %s %s <repo-path> <query> [--limit N] [--offset N]", appname.BinaryName, cmdName)
		}
		result, err := app.Query.SearchSymbolsResult(ctx, repoID, queryValue, *limit, *offset)
		if err != nil {
			return err
		}
		items := result.Matches
		payload := map[string]any{"matches": items, "matched": result.Matched, "count": len(items)}
		if project != nil {
			payload["matches"] = project(items)
		}
		return writeJSON(stdout, payload)
	case "callers":
		if symbol == "" {
			return fmt.Errorf("usage: %s %s <repo-path> <symbol> [--limit N] [--offset N]", appname.BinaryName, cmdName)
		}
		result, err := app.Query.FindCallersResult(ctx, repoID, symbol, 0, *limit, *offset)
		items := result.Callers
		if err != nil {
			return err
		}
		payload := map[string]any{"callers": items, "target_found": result.TargetFound, "count": len(items)}
		if len(result.UnresolvedHints) > 0 {
			payload["unresolved_hints"] = result.UnresolvedHints
		}
		if err := addGraphLimitations(ctx, app.Store, repoID, payload); err != nil {
			return err
		}
		return writeJSON(stdout, payload)
	case "callees":
		if symbol == "" {
			return fmt.Errorf("usage: %s %s <repo-path> <symbol> [--limit N] [--offset N]", appname.BinaryName, cmdName)
		}
		result, err := app.Query.FindCalleesResult(ctx, repoID, symbol, 0, *limit, *offset)
		items := result.Callees
		if err != nil {
			return err
		}
		payload := map[string]any{"callees": items, "target_found": result.TargetFound, "count": len(items)}
		if err := addGraphLimitations(ctx, app.Store, repoID, payload); err != nil {
			return err
		}
		return writeJSON(stdout, payload)
	case "impact":
		// Allow a positional symbol alongside --file, but do not override explicit --symbol flags.
		if symbol != "" && len(symbols) == 0 {
			symbols = append(symbols, symbol)
		}
		if len(symbols) == 0 && len(files) == 0 {
			return fmt.Errorf("usage: %s %s <repo-path> <symbol> [--file <path>]... [--depth N]", appname.BinaryName, cmdName)
		}
		// impact is a document about one change rather than a browsing page, so
		// an unspecified --limit means "as much as the ceiling allows", not the
		// 20-row default the search commands share.
		// An explicit --limit 0 spells "use the tool default" exactly as an
		// omitted flag does, so both must land on the same number. Testing only
		// limitSet let `--limit 0` fall through to the store's 20-row default
		// while the MCP tool answered with 500.
		impactLimit := *limit
		if !limitSet || *limit == 0 {
			impactLimit = limits.MaxPageForDetail(strings.TrimSpace(*detailFlag))
		}
		data, err := app.Query.ImpactRadius(ctx, repoID, symbols, files, *depth, impactLimit, *offset)
		if err != nil {
			return err
		}
		if project != nil {
			if syms, ok := data["symbols"].([]graph.Symbol); ok {
				projected := make(map[string]any, len(data))
				for key, value := range data {
					projected[key] = value
				}
				projected["symbols"] = project(syms)
				data = projected
			}
		}
		if err := addGraphLimitations(ctx, app.Store, repoID, data); err != nil {
			return err
		}
		return writeJSON(stdout, data)
	default:
		return fmt.Errorf("unknown query command %q", queryKind)
	}
}

func runServe(ctx context.Context, cfg config.Config, stdout, stderr io.Writer, args []string) error {
	return runServeWith(ctx, cfg, os.Stdin, stdout, stderr, args)
}

// runServeWith is runServe with the transport reader injected, so a test can
// drive a session to EOF and assert what each stream received. The split exists
// for one property in particular: stdout carries MCP and must stay clean, and
// that is only checkable if stdout is a buffer.
func runServeWith(ctx context.Context, cfg config.Config, in io.Reader, stdout, stderr io.Writer, args []string) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	repoRootFlag := fs.String("repo-root", "", "repository root")
	toolModeFlag := fs.String("tool-mode", "", "MCP tool surface: full (default) or gateway")
	usageSummaryFlag := fs.Bool("usage-summary", false, "on exit, print this session's local context-usage report to stderr")
	if err := fs.Parse(args); err != nil {
		return err
	}
	// Resolve the mode before opening the database: an invalid mode is a startup
	// error, never a silent fallback to the default surface.
	toolMode, err := mcp.ParseToolMode(*toolModeFlag)
	if err != nil {
		return err
	}
	repoRootCandidate := strings.TrimSpace(*repoRootFlag)
	if fs.NArg() > 1 || (repoRootCandidate != "" && fs.NArg() == 1 && fs.Arg(0) != repoRootCandidate) {
		return fmt.Errorf("serve takes one repository root, got %q and %q", repoRootCandidate, strings.Join(fs.Args(), " "))
	}
	if repoRootCandidate == "" && fs.NArg() > 0 {
		repoRootCandidate = fs.Arg(0)
	}
	repoRoot, dbPath, reason, err := resolveServeRoot(cfg, repoRootCandidate)
	var inactive noActiveRepoError
	if errors.As(err, &inactive) {
		fmt.Fprintf(stderr, "%s: %s\n", appname.BinaryName, inactive)
	} else if err != nil {
		return err
	}
	// opened is whichever App this session ends up holding: the existing graph
	// now, or the one index_repo creates later.
	var opened *App
	defer func() {
		if opened != nil {
			_ = opened.Close()
		}
	}()
	var server *mcp.Server
	if inactive != "" {
		server = mcp.NewInactiveServer(string(inactive), stderr)
	} else if dbPath != "" {
		app, repo, err := openIndexedApp(ctx, cfg, repoRoot, dbPath)
		switch {
		case err == nil:
			opened = app
			server = mcp.NewServer(repo.RootPath, repo.ID, app.Store, app.Indexer, app.Query, stderr)
			fmt.Fprintf(stderr, "%s: serving %s (%s); graph database %s\n", appname.BinaryName, repoRoot, reason, dbPath)
		case errors.Is(err, store.ErrRepoNotIndexed):
			// The database holds no graph yet: serve uninitialized below.
		case errors.As(err, new(repoMismatchError)):
			fmt.Fprintf(stderr, "%s: %v\n", appname.BinaryName, err)
			server = mcp.NewInactiveServer(err.Error(), stderr)
		default:
			return err
		}
	}
	if server == nil {
		server = mcp.NewUninitializedServer(repoRoot, func(ctx context.Context) (mcp.Backend, error) {
			app, _, repoID, err := openApp(ctx, cfg, repoRoot)
			if err != nil {
				return mcp.Backend{}, err
			}
			opened = app
			return mcp.Backend{RepoID: repoID, Store: app.Store, Indexer: app.Indexer, Query: app.Query}, nil
		}, stderr)
		fmt.Fprintf(stderr, "%s: serving %s (%s); not indexed yet, nothing is written until index_repo\n", appname.BinaryName, repoRoot, reason)
	}
	if err := server.SetToolMode(toolMode); err != nil {
		return err
	}
	if repoCfg, err := config.LoadRepo(repoRoot); err == nil {
		if repoCfg.Agent.Enabled || repoCfg.Agent.BaseURL != "" || repoCfg.Agent.Model != "" {
			server.SetAgentConfig(repoCfg.Agent.BaseURL, repoCfg.Agent.Model)
		}
	}
	serveErr := server.Serve(ctx, in, stdout, stderr)
	if *usageSummaryFlag {
		// stderr only, once, at exit: stdout is the MCP transport, and a meter that
		// wrote to it would corrupt every session it was measuring. The report is
		// the same document usage_stats returns, for clients that cannot call a
		// tool by name.
		writeUsageSummary(stderr, server.UsageSnapshot())
	}
	return serveErr
}

// noActiveRepoError means serve found no repository it may adopt. Serve still
// starts, so the client connects and every tool can tell the model why.
type noActiveRepoError string

func (e noActiveRepoError) Error() string { return string(e) }

// resolveServeRoot selects the one repository a serve process is scoped to,
// without creating anything, and says why. An explicit root is used whether or
// not it is indexed. Without one, the git toplevel of the working directory is
// adopted only when it already has a graph database: an MCP client launched in
// an arbitrary directory must not turn that directory into a repository. The
// working directory itself is never a fallback. Finding nothing to adopt is a
// noActiveRepoError.
func resolveServeRoot(cfg config.Config, explicit string) (root, dbPath, reason string, err error) {
	if explicit != "" {
		st, err := os.Stat(explicit)
		if err != nil {
			return "", "", "", fmt.Errorf("--repo-root %s: %w", explicit, err)
		}
		if !st.IsDir() {
			return "", "", "", fmt.Errorf("--repo-root %s is not a directory", explicit)
		}
		root, reason = explicit, "from --repo-root"
	} else {
		top, ok := config.GitTopLevel()
		if !ok {
			return "", "", "", noActiveRepoError(fmt.Sprintf("no active repository: the working directory is not inside a git repository; start %s serve with --repo-root <path>", appname.BinaryName))
		}
		root, reason = top, "git toplevel of the working directory, already indexed"
	}
	canonical, err := store.CanonicalRepoPath(root)
	if err != nil {
		return "", "", "", err
	}
	if dbPath, err = existingRepoDBPath(cfg, root, canonical); err != nil {
		return "", "", "", err
	}
	if dbPath == "" && explicit == "" {
		return "", "", "", noActiveRepoError(fmt.Sprintf("no active repository: %s has no %s graph database, and serve does not adopt an unindexed directory; start %s serve with --repo-root %s to index it on request, or run %s index %s first",
			root, appname.BinaryName, appname.BinaryName, root, appname.BinaryName, root))
	}
	return canonical, dbPath, reason, nil
}

// openIndexedApp opens an existing graph database for a long-lived session.
// Unlike openApp it never inserts a repo row: a database that holds no graph
// for root reports why instead of being rebound to it.
func openIndexedApp(ctx context.Context, cfg config.Config, root, dbPath string) (*App, graph.Repo, error) {
	s, err := store.OpenExistingWithOptions(dbPath, store.OpenOptions{PerformanceProfile: cfg.DBPerformanceProfile}, root)
	var mismatch *store.RepoMismatchError
	switch {
	case errors.As(err, &mismatch):
		return nil, graph.Repo{}, repoMismatchMessage(dbPath, mismatch.Recorded, root)
	case errors.Is(err, store.ErrRepoNotIndexed):
		return nil, graph.Repo{}, notIndexedError(fmt.Sprintf("%s is not indexed: %s holds no graph for it (run %s index %s)",
			root, dbPath, appname.BinaryName, root))
	case err != nil:
		return nil, graph.Repo{}, err
	}
	repo, found, err := s.FindRepo(ctx, root)
	if err == nil && !found {
		err = repoRowMissingError(ctx, s, root, dbPath)
	}
	if err != nil {
		_ = s.Close()
		return nil, graph.Repo{}, err
	}
	return newApp(s, repo.CanonicalPath), repo, nil
}

// writeUsageSummary prints a session's usage report to w. A marshal failure is
// dropped rather than reported: a diagnostic must never be the reason `serve`
// fails.
func writeUsageSummary(w io.Writer, report usage.Report) {
	payload, err := json.Marshal(report)
	if err != nil {
		return
	}
	fmt.Fprintf(w, "codegraph: usage summary (local estimate, not provider billing): %s\n", payload)
}

// runWatch stops in order on SIGINT or SIGTERM: the watcher is canceled and
// joined, with --jsonl the terminal events are written, and then the store is
// closed. The process then exits with 128 plus the signal number, unless a
// watcher error wins the race and is returned instead. A signal before the
// store has opened can exit the same way without any events.
func runWatch(ctx context.Context, cfg config.Config, stdout io.Writer, args []string) error {
	ctx, stopSignals := watchSignalContext(ctx)
	defer stopSignals()
	err := watchRepo(ctx, cfg, stdout, args)
	if sig, ok := stopSignal(ctx); ok && errors.Is(err, context.Canceled) {
		code := 1
		if num, isNum := sig.(syscall.Signal); isNum {
			code = 128 + int(num)
		}
		return &ExitError{Code: code}
	}
	return err
}

type watchSignalCause struct{ sig os.Signal }

func (c watchSignalCause) Error() string { return c.sig.String() + " signal received" }

// watchSignalContext cancels ctx on the first SIGINT or SIGTERM, then restores
// the default handling so a second signal still kills a stuck shutdown.
func watchSignalContext(parent context.Context) (context.Context, func()) {
	ctx, cancel := context.WithCancelCause(parent)
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, os.Interrupt, syscall.SIGTERM)
	go func() {
		select {
		case sig := <-ch:
			signal.Stop(ch)
			cancel(watchSignalCause{sig})
		case <-ctx.Done():
		}
	}()
	return ctx, func() {
		signal.Stop(ch)
		cancel(nil)
	}
}

func stopSignal(ctx context.Context) (os.Signal, bool) {
	var cause watchSignalCause
	if errors.As(context.Cause(ctx), &cause) {
		return cause.sig, true
	}
	return nil, false
}

func watchRepo(ctx context.Context, cfg config.Config, stdout io.Writer, args []string) error {
	fs := flag.NewFlagSet("watch", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	jsonl := fs.Bool("jsonl", false, "output line-delimited JSON events")
	repoRootFlag := fs.String("repo-root", "", "repository root")
	if err := fs.Parse(args); err != nil {
		return err
	}
	repoRootCandidate := strings.TrimSpace(*repoRootFlag)
	if repoRootCandidate == "" && fs.NArg() > 0 {
		repoRootCandidate = fs.Arg(0)
	}
	repoRoot, err := config.ResolveRepoRoot(repoRootCandidate, "")
	if err != nil {
		return err
	}
	canonical, err := store.CanonicalRepoPath(repoRoot)
	if err != nil {
		return err
	}
	dbPath, err := dbPathForRepo(cfg, repoRoot, canonical)
	if err != nil {
		return err
	}
	// A rebuild replaces the database while it holds the writer lock, after
	// checking for watcher locks. Opening the database and taking a watcher
	// lock under the writer lock leaves no point where a rebuild finds no
	// watcher lock yet replaces the file this watcher opened.
	openCtx, releaseWriter, err := store.AcquireRepositoryScan(ctx, dbPath, canonical)
	if err != nil {
		return fmt.Errorf("watch cannot start: %w", err)
	}
	app, repo, repoID, err := openApp(openCtx, cfg, repoRoot)
	if err != nil {
		releaseWriter()
		return err
	}
	defer app.Close()
	watchStartHook("opened")
	startLock, err := app.Store.OpenWatcherLock(repoID)
	if err == nil {
		err = startLock.Hold()
	}
	if err == nil {
		watchStartHook("locked")
	}
	releaseWriter()
	// Held until the watcher holds its own locks, which it takes before ready.
	defer startLock.Close()
	if err != nil {
		return err
	}
	if *jsonl {
		if err := writeJSONL(stdout, map[string]any{
			"type":      "watch_started",
			"repo_root": repo.RootPath,
			"repo_id":   repoID,
		}); err != nil {
			return err
		}
	} else {
		fmt.Fprintf(stdout, "watching %s\n", repo.RootPath)
	}
	w := watcher.New(app.Store, app.Indexer)
	var reporterDone sync.WaitGroup
	reporterCtx, reporterCancel := context.WithCancel(ctx)
	var writeMu sync.Mutex
	writeEvent := func(event map[string]any) {
		writeMu.Lock()
		defer writeMu.Unlock()
		_ = writeJSONL(stdout, event)
	}
	if *jsonl {
		reporterDone.Go(func() {
			heartbeatEvery := 2 * time.Second
			if cfg.WatchDebounce > 0 && cfg.WatchDebounce > heartbeatEvery {
				heartbeatEvery = cfg.WatchDebounce
			}
			ticker := time.NewTicker(heartbeatEvery)
			defer ticker.Stop()
			var prev watcher.WatchStats
			for {
				select {
				case <-reporterCtx.Done():
					return
				case <-ticker.C:
					current := w.Stats()
					writeEvent(map[string]any{
						"type":      "watch_heartbeat",
						"repo_root": repo.RootPath,
						"repo_id":   repoID,
						"stats":     current,
					})
					flushDelta := current.FlushRuns - prev.FlushRuns
					if flushDelta > 0 || current.FlushErrors > prev.FlushErrors || current.QueueErrors > prev.QueueErrors {
						writeEvent(map[string]any{
							"type":               "watch_flush_summary",
							"repo_root":          repo.RootPath,
							"repo_id":            repoID,
							"stats":              current,
							"delta_flush_runs":   flushDelta,
							"delta_flush_errors": current.FlushErrors - prev.FlushErrors,
							"delta_queue_errors": current.QueueErrors - prev.QueueErrors,
						})
					}
					prev = current
				}
			}
		})
	}
	statusEvent := func(runState string) map[string]any {
		return map[string]any{
			"type":        "watch_status",
			"repo_root":   repo.RootPath,
			"repo_id":     repoID,
			"run_state":   runState,
			"observed_at": time.Now().UTC().Format(time.RFC3339Nano),
		}
	}
	var ready func()
	if *jsonl {
		writeEvent(statusEvent(watchRunStarting))
		ready = func() {
			// Readiness is reported synchronously by the watcher; a caller that
			// canceled first must never see watching.
			if ctx.Err() != nil {
				return
			}
			writeEvent(statusEvent(watchRunWatching))
		}
	}
	started := func() {
		startLock.Close()
		if ready != nil {
			ready()
		}
	}
	watchStartHook("run")
	err = w.RunWithReady(ctx, repo.RootPath, repoID, cfg.WatchDebounce, started)
	reporterCancel()
	reporterDone.Wait()
	if *jsonl {
		var errDetail string
		if err != nil {
			errDetail = sanitizeWatchError(err, repo.RootPath)
		}
		terminal := statusEvent(watchRunStopped)
		sig, signaled := stopSignal(ctx)
		switch {
		case err == nil:
			terminal["reason"] = "completed"
		case errors.Is(err, context.Canceled) && signaled:
			terminal["reason"] = "signal"
			terminal["signal"] = sig.String()
		case ctx.Err() != nil && errors.Is(err, context.Canceled):
			terminal["reason"] = "context_canceled"
		case ctx.Err() != nil && errors.Is(err, context.DeadlineExceeded):
			terminal["reason"] = "context_deadline_exceeded"
		default:
			terminal["run_state"] = watchRunFailed
			terminal["error"] = errDetail
		}
		_ = writeJSONL(stdout, terminal)
		event := map[string]any{
			"type":      "watch_stopped",
			"repo_root": repo.RootPath,
			"repo_id":   repoID,
			"stats":     w.Stats(),
		}
		if err != nil {
			event["error"] = errDetail
		}
		_ = writeJSONL(stdout, event)
	}
	return err
}

// Local watch_status run states. They describe only what this invocation
// observed; they make no claim about other processes or index freshness.
const (
	watchRunStarting = "starting"
	watchRunWatching = "watching"
	watchRunStopped  = "stopped"
	watchRunFailed   = "failed"
)

// maxWatchErrorBytes bounds the sanitized fatal error detail in watch events.
const maxWatchErrorBytes = 512

// sanitizeWatchError replaces the repository root and the user home directory
// in a fatal watcher error so JSONL output does not leak absolute paths, and
// bounds the result to maxWatchErrorBytes on a UTF-8 boundary.
func sanitizeWatchError(err error, repoRoot string) string {
	msg := err.Error()
	if repoRoot != "" {
		msg = strings.ReplaceAll(msg, repoRoot, "<repo>")
	}
	if home, homeErr := os.UserHomeDir(); homeErr == nil && home != "" && home != string(filepath.Separator) {
		msg = strings.ReplaceAll(msg, home, "~")
	}
	if len(msg) > maxWatchErrorBytes {
		cut := maxWatchErrorBytes
		for cut > 0 && !utf8.RuneStart(msg[cut]) {
			cut--
		}
		msg = msg[:cut] + "...(truncated)"
	}
	return msg
}

func runGraph(ctx context.Context, cfg config.Config, stdout io.Writer, args []string) error {
	usage := func() error {
		// `flag` stops parsing at the first non-flag arg, so flags must come before <repo-path>.
		return fmt.Errorf("usage: %s graph export [--format json|dot] [--symbol name] [--focus-symbol name] [--limit N] [--offset N] [--jsonl] <repo-path>", appname.BinaryName)
	}
	if len(args) == 0 {
		return usage()
	}
	switch args[0] {
	case "export":
	default:
		return usage()
	}
	fs := flag.NewFlagSet("graph export", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	format := fs.String("format", "json", "output format (json|dot)")
	symbol := fs.String("symbol", "", "focus symbol")
	focusSymbol := fs.String("focus-symbol", "", "focus symbol")
	limit := fs.Int("limit", 0, "page size for JSON export")
	offset := fs.Int("offset", 0, "offset for JSON export")
	jsonl := fs.Bool("jsonl", false, "stream graph as line-delimited JSON")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	// Export is its own family: --limit 0 means "the whole repository", and it
	// streams, so peak memory stays O(page) at any repository size. Only the
	// paged form materialises, so only it needs a ceiling -- and the remedy is
	// the cheaper path, not a smaller number.
	if *limit < 0 {
		return fmt.Errorf("--limit must be 0 or more; 0 exports the whole repository as a stream")
	}
	if *limit > limits.MaxExportPage {
		return fmt.Errorf("--limit must be at most %d; use --limit 0 to export the whole repository as a stream", limits.MaxExportPage)
	}
	if *offset < 0 {
		return fmt.Errorf("--offset must be 0 or more")
	}
	repoRoot := "."
	if fs.NArg() > 0 {
		repoRoot = fs.Arg(0)
	}
	app, _, repoID, err := openExistingApp(ctx, cfg, repoRoot)
	if err != nil {
		return err
	}
	defer app.Close()
	exp := export.New(app.Query)
	selectedSymbol := strings.TrimSpace(*symbol)
	if selectedSymbol == "" {
		selectedSymbol = strings.TrimSpace(*focusSymbol)
	}
	if *jsonl {
		return exp.StreamJSONL(ctx, stdout, repoID, *limit)
	}
	if *format == "dot" {
		// Unbounded no-focus DOT: stream nodes via paged DISTINCT
		// qualified_name and edges via ExportEdgesPage so peak memory is
		// O(pageSize) instead of O(repo). Focused DOT (--symbol) keeps the
		// byte-slice GraphSnapshot path because the bounded subgraph is
		// already O(subgraph) and matches the focused-edge dedup shape.
		if selectedSymbol == "" {
			return exp.DOTStream(ctx, stdout, repoID, 0)
		}
		out, err := exp.DOT(ctx, repoID, selectedSymbol, 2)
		if err != nil {
			return err
		}
		_, err = stdout.Write(out)
		return err
	}
	// Unbounded no-focus JSON: stream straight to stdout via paged loaders so
	// peak memory is O(pageSize) instead of O(repo). Bounded/focused paths
	// keep the byte-slice JSONPaged shape (single MarshalIndent call).
	if selectedSymbol == "" && *limit <= 0 {
		return exp.JSONStream(ctx, stdout, repoID, 0)
	}
	out, err := exp.JSONPaged(ctx, repoID, selectedSymbol, 2, *limit, *offset)
	if err != nil {
		return err
	}
	_, err = stdout.Write(out)
	return err
}

func runVisualize(ctx context.Context, cfg config.Config, stdout io.Writer, args []string) error {
	fs := flag.NewFlagSet("visualize", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	repoRootFlag := fs.String("repo-root", "", "repository root")
	symbol := fs.String("symbol", "", "focus on a specific symbol")
	output := fs.String("output", "", "write HTML to this file instead of opening a browser")
	depth := fs.Int("depth", 2, "traversal depth from focus symbol")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *depth < 0 || *depth > limits.MaxDepth {
		return fmt.Errorf("--depth must be between 0 and %d", limits.MaxDepth)
	}

	repoRootCandidate := strings.TrimSpace(*repoRootFlag)
	if repoRootCandidate == "" && fs.NArg() > 0 {
		repoRootCandidate = fs.Arg(0)
	}
	repoRoot, err := config.ResolveRepoRoot(repoRootCandidate, "")
	if err != nil {
		return err
	}

	app, _, repoID, err := openExistingApp(ctx, cfg, repoRoot)
	if err != nil {
		return err
	}
	defer app.Close()

	symbols, edges, err := app.Query.GraphSnapshot(ctx, repoID, strings.TrimSpace(*symbol), *depth)
	if err != nil {
		return err
	}

	if *output != "" {
		f, err := os.Create(*output)
		if err != nil {
			return err
		}
		defer f.Close()
		if err := viz.GenerateHTML(f, symbols, edges); err != nil {
			return err
		}
		fmt.Fprintf(stdout, "wrote %s\n", *output)
		return nil
	}

	tmp, err := os.CreateTemp("", appname.BinaryName+"-viz-*.html")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if err := viz.GenerateHTML(tmp, symbols, edges); err != nil {
		tmp.Close()
		return err
	}
	tmp.Close()

	fmt.Fprintf(stdout, "opening %s\n", tmpPath)
	return openBrowser(tmpPath)
}

func openBrowser(url string) error {
	switch runtime.GOOS {
	case "darwin":
		return exec.Command("open", url).Start()
	case "linux":
		return exec.Command("xdg-open", url).Start()
	case "windows":
		return exec.Command("cmd", "/c", "start", url).Start()
	default:
		return fmt.Errorf("unsupported platform %s; open %s manually", runtime.GOOS, url)
	}
}

func runClean(ctx context.Context, cfg config.Config, stdout io.Writer, args []string) error {
	fs := flag.NewFlagSet("clean", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	vacuum := fs.Bool("vacuum", false, "run VACUUM on databases")
	ftsOptimize := fs.Bool("fts-optimize", false, "run FTS optimize on databases (symbol_fts)")
	analyze := fs.Bool("analyze", false, "run ANALYZE on databases")
	walCheckpointTruncate := fs.Bool("wal-checkpoint-truncate", false, "run PRAGMA wal_checkpoint(TRUNCATE) on databases")
	incrementalVacuum := fs.Bool("incremental-vacuum", false, "run PRAGMA incremental_vacuum (requires auto_vacuum=INCREMENTAL)")
	repoRootFlag := fs.String("repo-root", "", "repository root to clean")

	repoRootCandidate, err := parseOptionalRepoRootArg(fs, args, repoRootFlag, "")
	if err != nil {
		return err
	}
	repoRoot, err := config.ResolveRepoRoot(repoRootCandidate, "")
	if err != nil {
		return err
	}

	type dbResult struct {
		Path                    string                     `json:"path"`
		Action                  string                     `json:"action"`
		SizeBefore              int64                      `json:"size_before_bytes"`
		SizeAfter               int64                      `json:"size_after_bytes"`
		ReclaimedBytes          int64                      `json:"reclaimed_bytes"`
		Vacuumed                bool                       `json:"vacuumed,omitempty"`
		FTSOptimized            bool                       `json:"fts_optimized,omitempty"`
		FTSOptimizeMS           int64                      `json:"fts_optimize_ms,omitempty"`
		Analyzed                bool                       `json:"analyzed,omitempty"`
		AnalyzeMS               int64                      `json:"analyze_ms,omitempty"`
		WALCheckpoint           *store.WalCheckpointResult `json:"wal_checkpoint,omitempty"`
		IncVacuumed             bool                       `json:"incremental_vacuumed,omitempty"`
		IncVacuumMS             int64                      `json:"incremental_vacuum_ms,omitempty"`
		IncVacuumBeforeFreelist int64                      `json:"incremental_vacuum_before_freelist_pages,omitempty"`
		IncVacuumAfterFreelist  int64                      `json:"incremental_vacuum_after_freelist_pages,omitempty"`
		CanonicalRepo           string                     `json:"canonical_repo,omitempty"`
		Error                   string                     `json:"error,omitempty"`
	}
	report := map[string]any{
		"vacuum":                  *vacuum,
		"fts_optimize":            *ftsOptimize,
		"analyze":                 *analyze,
		"wal_checkpoint_truncate": *walCheckpointTruncate,
		"incremental_vacuum":      *incrementalVacuum,
		"dbs":                     []dbResult{},
	}
	results := make([]dbResult, 0)
	var reclaimed int64

	runAnalyze := func(ctx context.Context, s *store.Store, res *dbResult) error {
		dur, err := s.Analyze(ctx)
		if err != nil {
			return err
		}
		res.Analyzed = true
		res.AnalyzeMS = dur.Milliseconds()
		return nil
	}
	runWalCheckpointTruncate := func(ctx context.Context, s *store.Store, res *dbResult) error {
		walRes, err := s.WalCheckpointTruncate(ctx)
		if err != nil {
			return err
		}
		res.WALCheckpoint = &walRes
		return nil
	}
	runIncrementalVacuumAll := func(ctx context.Context, s *store.Store, res *dbResult) error {
		beforePages, afterPages, dur, err := s.IncrementalVacuumAll(ctx)
		if err != nil {
			return err
		}
		res.IncVacuumed = true
		res.IncVacuumMS = dur.Milliseconds()
		res.IncVacuumBeforeFreelist = beforePages
		res.IncVacuumAfterFreelist = afterPages
		return nil
	}

	if repoRoot != "" {
		canonical, err := store.CanonicalRepoPath(repoRoot)
		if err != nil {
			return err
		}
		// Maintenance applies to an existing graph only; cleaning a repository
		// must never be how its database gets created.
		dbPath, err := existingRepoDBPath(cfg, repoRoot, canonical)
		if err != nil {
			return err
		}
		if dbPath == "" {
			return notIndexedError(fmt.Sprintf("%s is not indexed: no graph database found (run %s index %s)",
				repoRoot, appname.BinaryName, repoRoot))
		}
		res := dbResult{Path: dbPath, CanonicalRepo: canonical}
		before := fileSize(dbPath)
		res.SizeBefore = before
		s, err := store.OpenExistingWithOptions(dbPath, store.OpenOptions{PerformanceProfile: cfg.DBPerformanceProfile}, repoRoot)
		if err != nil {
			return err
		}
		defer s.Close()
		if *analyze {
			if err := runAnalyze(ctx, s, &res); err != nil {
				return err
			}
		}
		if *ftsOptimize {
			dur, err := s.OptimizeFTS(ctx)
			if err != nil {
				return err
			}
			res.FTSOptimized = true
			res.FTSOptimizeMS = dur.Milliseconds()
		}
		if *walCheckpointTruncate {
			if err := runWalCheckpointTruncate(ctx, s, &res); err != nil {
				return err
			}
		}
		if *incrementalVacuum {
			if err := runIncrementalVacuumAll(ctx, s, &res); err != nil {
				return err
			}
		}
		if *vacuum {
			if err := s.Vacuum(ctx); err != nil {
				return err
			}
			res.Vacuumed = true
			res.Action = "vacuumed"
		} else if *incrementalVacuum {
			res.Action = "incremental_vacuumed"
		} else if *walCheckpointTruncate {
			res.Action = "wal_checkpointed"
		} else if *analyze {
			res.Action = "analyzed"
		} else if *ftsOptimize {
			res.Action = "fts_optimized"
		} else {
			res.Action = "inspected"
		}
		after := fileSize(dbPath)
		res.SizeAfter = after
		if before > after {
			res.ReclaimedBytes = before - after
			reclaimed += res.ReclaimedBytes
		}
		results = append(results, res)
		report["dbs"] = results
		report["reclaimed_bytes"] = reclaimed
		return writeJSON(stdout, report)
	}

	if err := os.MkdirAll(cfg.DBDir, 0o755); err != nil {
		return err
	}
	entries, err := os.ReadDir(cfg.DBDir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(strings.ToLower(entry.Name()), ".sqlite") || !strings.HasPrefix(strings.ToLower(entry.Name()), "codegraph.v2-") {
			continue
		}
		dbPath := filepath.Join(cfg.DBDir, entry.Name())
		sizeBefore := fileSize(dbPath) + fileSize(dbPath+"-wal") + fileSize(dbPath+"-shm")
		res := dbResult{Path: dbPath, SizeBefore: sizeBefore}
		s, err := store.OpenExistingWithOptions(dbPath, store.OpenOptions{PerformanceProfile: cfg.DBPerformanceProfile}, "")
		if err != nil {
			res.Action = "skipped"
			res.Error = err.Error()
			results = append(results, res)
			continue
		}
		repo, ok, repoErr := s.PrimaryRepo(ctx)
		if repoErr != nil {
			_ = s.Close()
			res.Action = "skipped"
			res.Error = repoErr.Error()
			results = append(results, res)
			continue
		}
		if !ok {
			_ = s.Close()
			if err := removeSQLiteFiles(dbPath); err == nil {
				res.Action = "deleted_orphan"
				res.ReclaimedBytes = sizeBefore
				reclaimed += sizeBefore
			} else {
				res.Action = "skipped"
				res.Error = err.Error()
			}
			results = append(results, res)
			continue
		}
		res.CanonicalRepo = repo.CanonicalPath
		if _, err := os.Stat(repo.CanonicalPath); err != nil {
			_ = s.Close()
			if err := removeSQLiteFiles(dbPath); err == nil {
				res.Action = "deleted_orphan"
				res.ReclaimedBytes = sizeBefore
				reclaimed += sizeBefore
			} else {
				res.Action = "skipped"
				res.Error = err.Error()
			}
			results = append(results, res)
			continue
		}
		if !*vacuum {
			res.Action = "kept"
		}
		if *analyze {
			if err := runAnalyze(ctx, s, &res); err != nil {
				_ = s.Close()
				res.Action = "skipped"
				res.Error = err.Error()
				results = append(results, res)
				continue
			}
			if !*vacuum && !*ftsOptimize && res.Action == "kept" {
				res.Action = "analyzed"
			}
		}
		if *ftsOptimize {
			dur, err := s.OptimizeFTS(ctx)
			if err != nil {
				_ = s.Close()
				res.Action = "skipped"
				res.Error = err.Error()
				results = append(results, res)
				continue
			}
			res.FTSOptimized = true
			res.FTSOptimizeMS = dur.Milliseconds()
			if !*vacuum && res.Action == "kept" {
				res.Action = "fts_optimized"
			}
		}
		if *walCheckpointTruncate {
			if err := runWalCheckpointTruncate(ctx, s, &res); err != nil {
				_ = s.Close()
				res.Action = "skipped"
				res.Error = err.Error()
				results = append(results, res)
				continue
			}
			if !*vacuum && !*ftsOptimize && !*analyze && res.Action == "kept" {
				res.Action = "wal_checkpointed"
			}
		}
		if *incrementalVacuum {
			if err := runIncrementalVacuumAll(ctx, s, &res); err != nil {
				_ = s.Close()
				res.Action = "skipped"
				res.Error = err.Error()
				results = append(results, res)
				continue
			}
			if !*vacuum && !*ftsOptimize && !*analyze && !*walCheckpointTruncate && res.Action == "kept" {
				res.Action = "incremental_vacuumed"
			}
		}
		if *vacuum {
			if err := s.Vacuum(ctx); err != nil {
				_ = s.Close()
				res.Action = "skipped"
				res.Error = err.Error()
				results = append(results, res)
				continue
			}
			res.Vacuumed = true
			res.Action = "vacuumed"
		}
		_ = s.Close()
		sizeAfter := fileSize(dbPath)
		res.SizeAfter = sizeAfter
		if sizeBefore > sizeAfter {
			res.ReclaimedBytes = sizeBefore - sizeAfter
			reclaimed += res.ReclaimedBytes
		}
		results = append(results, res)
	}

	report["dbs"] = results
	report["reclaimed_bytes"] = reclaimed
	return writeJSON(stdout, report)
}

func fileSize(path string) int64 {
	info, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return info.Size()
}

func removeSQLiteFiles(path string) error {
	for _, candidate := range []string{path + "-wal", path + "-shm", path + "-journal", path} {
		if err := os.Remove(candidate); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

type App struct {
	Store   *store.Store
	Indexer *indexer.Indexer
	Query   *query.Service
}

func (a *App) Close() error {
	return a.Store.Close()
}

func openApp(ctx context.Context, cfg config.Config, repoRoot string) (*App, graphRepo, int64, error) {
	canonical, err := store.CanonicalRepoPath(repoRoot)
	if err != nil {
		return nil, graphRepo{}, 0, err
	}
	dbPath, err := dbPathForRepo(cfg, repoRoot, canonical)
	if err != nil {
		return nil, graphRepo{}, 0, err
	}
	s, err := store.OpenWithOptions(dbPath, store.OpenOptions{
		PerformanceProfile: cfg.DBPerformanceProfile,
	})
	if err != nil {
		return nil, graphRepo{}, 0, err
	}
	repo, err := s.UpsertRepo(ctx, canonical)
	if err != nil {
		_ = s.Close()
		return nil, graphRepo{}, 0, err
	}
	return newApp(s, canonical), graphRepo{ID: repo.ID, RootPath: repo.RootPath}, repo.ID, nil
}

func newApp(s *store.Store, canonical string) *App {
	repoCfg, _ := config.LoadRepo(canonical)
	embedder := newEmbedder(repoCfg.Embedding)
	return &App{
		Store:   s,
		Indexer: indexer.New(s, newDefaultRegistry(), embedder),
		Query:   query.New(s, embedder),
	}
}

func newEmbedder(cfg config.EmbeddingConfig) embedding.Embedder {
	if !cfg.Enabled {
		return nil
	}
	return embedding.NewOllama(embedding.OllamaConfig{
		BaseURL:    cfg.BaseURL,
		Model:      cfg.Model,
		Dimensions: cfg.Dimensions,
	})
}

var repoDBRemove = os.Remove

// watchStartHook marks the stages of watch startup (opened, locked, run); tests
// pause there.
var watchStartHook = func(stage string) {}

func dbPathForRepo(cfg config.Config, repoRoot, canonical string) (string, error) {
	paths, err := repoDBPathsForRepo(cfg, repoRoot, canonical)
	if err != nil {
		return "", err
	}
	if existing, err := existingRepoDBPath(cfg, repoRoot, canonical); err != nil {
		return "", err
	} else if existing != "" {
		return existing, nil
	}
	if config.IsRepoDBDir(cfg.DBDir) {
		if err := os.MkdirAll(filepath.Dir(paths[0]), 0o755); err != nil {
			return "", err
		}
		return paths[0], nil
	}
	return paths[0], nil
}

// repoDBPathsForRepo derives the database path from the canonical root, the
// same identity the repo row is keyed by, so a symlinked spelling of a root can
// never name a different database than the root itself.
func repoDBPathsForRepo(cfg config.Config, repoRoot, canonical string) ([]string, error) {
	paths := make([]string, 0, 1)
	if config.IsRepoDBDir(cfg.DBDir) {
		paths = append(paths, filepath.Join(canonical, config.RepoArtifactsDir, store.RepoDatabaseFileName))
	} else {
		paths = append(paths, filepath.Join(cfg.DBDir, store.V2DBFileNameForRepo(canonical)))
	}
	return paths, nil
}

// repoDBCompatibilityPaths includes the current identity and the historical
// spelling used before physical path normalization. Callers use it only when
// discovering or removing an existing database; new databases use the current
// path exclusively.
func repoDBCompatibilityPaths(cfg config.Config, repoRoot, canonical string) ([]string, error) {
	paths, err := repoDBPathsForRepo(cfg, repoRoot, canonical)
	if err != nil {
		return nil, err
	}
	legacy, err := legacyCanonicalRepoPath(repoRoot)
	if err != nil {
		return nil, err
	}
	if legacy != canonical {
		var legacyPath string
		if config.IsRepoDBDir(cfg.DBDir) {
			legacyPath = filepath.Join(legacy, config.RepoArtifactsDir, store.RepoDatabaseFileName)
		} else {
			legacyPath = filepath.Join(cfg.DBDir, store.V2DBFileNameForRepo(legacy))
		}
		if legacyPath != paths[0] {
			paths = append(paths, legacyPath)
		}
	}
	if len(paths) > 1 {
		unique := paths[:1]
		for _, path := range paths[1:] {
			duplicate := false
			for _, prior := range unique {
				if path == prior {
					duplicate = true
					break
				}
			}
			if !duplicate {
				unique = append(unique, path)
			}
		}
		paths = unique
	}
	if !config.IsRepoDBDir(cfg.DBDir) {
		historical, err := historicalRepoDBPaths(cfg.DBDir, canonical)
		if err != nil {
			return nil, err
		}
		paths = append(paths, historical...)
	}
	return paths, nil
}

// historicalRepoDBPaths finds databases written under an older lexical alias.
// It is a discovery-only fallback: candidates are opened read-only and matched
// by their recorded repository identity before any caller can select them.
func historicalRepoDBPaths(dbDir, canonical string) ([]string, error) {
	entries, err := os.ReadDir(dbDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("read repository database directory %q: %w", dbDir, err)
	}
	paths := make([]string, 0)
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasPrefix(entry.Name(), "codegraph.v2-") || !strings.HasSuffix(entry.Name(), ".sqlite") {
			continue
		}
		path := filepath.Join(dbDir, entry.Name())
		s, err := store.OpenReadOnly(path, store.OpenOptions{})
		if err != nil {
			continue
		}
		repo, found, repoErr := s.PrimaryRepo(context.Background())
		_ = s.Close()
		if repoErr != nil || !found {
			continue
		}
		stored, err := store.CanonicalRepoPath(repo.CanonicalPath)
		if err == nil && stored == canonical {
			paths = append(paths, path)
		}
	}
	return paths, nil
}

func legacyCanonicalRepoPath(repoRoot string) (string, error) {
	abs, err := filepath.Abs(repoRoot)
	if err != nil {
		return "", err
	}
	eval, err := filepath.EvalSymlinks(abs)
	if err == nil {
		return filepath.Clean(eval), nil
	}
	if _, lstatErr := os.Lstat(abs); lstatErr != nil && !errors.Is(lstatErr, os.ErrNotExist) {
		return "", fmt.Errorf("inspect legacy repository path %q: %w", repoRoot, lstatErr)
	}
	return filepath.Clean(abs), nil
}

func removeRepoDBFiles(cfg config.Config, repoRoot, canonical string) ([]string, error) {
	paths, err := repoDBCompatibilityPaths(cfg, repoRoot, canonical)
	if err != nil {
		return nil, err
	}
	if _, err := selectExistingRepoDB(paths, repoRoot); err != nil {
		return nil, fmt.Errorf("refusing destructive rebuild: %w", err)
	}
	removed := make([]string, 0, len(paths)*3)
	seen := map[string]struct{}{}
	for _, path := range paths {
		for _, candidate := range []string{path, path + "-wal", path + "-shm", path + "-journal"} {
			if _, ok := seen[candidate]; ok {
				continue
			}
			seen[candidate] = struct{}{}
			if err := repoDBRemove(candidate); err != nil {
				if errors.Is(err, os.ErrNotExist) {
					continue
				}
				return nil, fmt.Errorf("rebuild cannot remove repo database file %q; it may be in use by codegraph serve or another codegraph process. Stop those processes and retry: %w", candidate, err)
			}
			removed = append(removed, candidate)
		}
	}
	return removed, nil
}

type graphRepo struct {
	ID       int64
	RootPath string
}

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func writeJSONL(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}

func runAffectedTests(ctx context.Context, cfg config.Config, stdout, stderr io.Writer, cmdName string, args []string) error {
	fs := flag.NewFlagSet(cmdName, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	repoRootFlag := fs.String("repo-root", "", "repository root")
	stdinFlag := fs.Bool("stdin", false, "read file paths from stdin (one per line)")
	jsonFlag := fs.Bool("json", false, "output as JSON")
	limit := fs.Int("limit", 50, "maximum number of test results")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *limit < 0 || *limit > limits.MaxPage {
		return fmt.Errorf("--limit must be between 0 and %d", limits.MaxPage)
	}

	repoRootCandidate := strings.TrimSpace(*repoRootFlag)
	repoRoot, err := config.ResolveRepoRoot(repoRootCandidate, "")
	if err != nil {
		return err
	}

	var files []string
	if *stdinFlag {
		scanner := bufio.NewScanner(os.Stdin)
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line != "" {
				files = append(files, line)
			}
		}
		if err := scanner.Err(); err != nil {
			return fmt.Errorf("reading stdin: %w", err)
		}
	}
	files = append(files, fs.Args()...)

	if len(files) == 0 {
		return fmt.Errorf("usage: %s %s [--repo-root PATH] [--stdin] [--json] [--limit N] <file>...", appname.BinaryName, cmdName)
	}

	app, _, repoID, err := openExistingApp(ctx, cfg, repoRoot)
	if err != nil {
		return err
	}
	defer app.Close()

	tests, err := app.Query.RelatedTestsForFiles(ctx, repoID, files, *limit, 0)
	if err != nil {
		return err
	}

	if *jsonFlag {
		if tests == nil {
			tests = []store.RelatedTest{}
		}
		payload := map[string]any{
			"affected_tests": tests,
			"count":          len(tests),
		}
		if err := addGraphLimitations(ctx, app.Store, repoID, payload); err != nil {
			return err
		}
		return writeJSON(stdout, payload)
	}

	// stdout stays a bare path list for pipes; the limitation goes to stderr,
	// one line, so a script still sees that an empty list proves nothing.
	limitations, err := app.Store.GraphLimitations(ctx, repoID)
	if err != nil {
		return err
	}
	if len(limitations) > 0 {
		parts := make([]string, len(limitations))
		for i, l := range limitations {
			parts[i] = l.Language + "=" + l.Capability
		}
		fmt.Fprintf(stderr, "limitations: %s; related tests may be incomplete\n", strings.Join(parts, ", "))
	}
	seen := map[string]bool{}
	for _, t := range tests {
		if !seen[t.File] {
			seen[t.File] = true
			fmt.Fprintln(stdout, t.File)
		}
	}
	return nil
}

func parseIndexArgs(args []string) (repoRoot string, jsonl bool, force bool, rebuild bool, noHistory bool, err error) {
	for _, arg := range args {
		switch arg {
		case "--no-history":
			noHistory = true
		case "--jsonl":
			jsonl = true
		case "--force":
			force = true
		case "--rebuild":
			rebuild = true
		default:
			if strings.HasPrefix(arg, "-") {
				return "", false, false, false, false, fmt.Errorf("flag provided but not defined: %s", arg)
			}
			if repoRoot == "" {
				repoRoot = arg
				continue
			}
			return "", false, false, false, false, fmt.Errorf("index accepts at most one repo path")
		}
	}
	return repoRoot, jsonl, force, rebuild, noHistory, nil
}

func printUsage(w io.Writer) { printRootHelp(w) }

func printRootHelp(w io.Writer) {
	fmt.Fprintf(w, "%s - local-first code context engine and MCP server\n\n", appname.BinaryName)
	fmt.Fprintln(w, "Usage:")
	fmt.Fprintf(w, "  %s <command> [args]\n", appname.BinaryName)
	fmt.Fprintf(w, "  %s --version\n", appname.BinaryName)
	fmt.Fprintf(w, "  %s -v\n", appname.BinaryName)
	fmt.Fprintf(w, "  %s --help\n", appname.BinaryName)
	fmt.Fprintf(w, "  %s help\n\n", appname.BinaryName)

	fmt.Fprintln(w, "Commands:")
	for _, cmd := range commands() {
		// Use the first usage line as the synopsis so help stays stable even if
		// additional notes exist below it (jsonl hints, etc.).
		synopsis := cmd.name
		if len(cmd.usageLines) > 0 {
			synopsis = strings.TrimSpace(cmd.usageLines[0])
		}
		if len(cmd.aliases) > 0 {
			synopsis = fmt.Sprintf("%s (aliases: %s)", synopsis, strings.Join(cmd.aliases, ", "))
		}
		if cmd.description != "" {
			fmt.Fprintf(w, "  %s  - %s\n", synopsis, cmd.description)
		} else {
			fmt.Fprintf(w, "  %s\n", synopsis)
		}
	}

	fmt.Fprintln(w, "\nExamples:")
	fmt.Fprintf(w, "  %s --version\n", appname.BinaryName)
	fmt.Fprintf(w, "  %s help index\n", appname.BinaryName)
	fmt.Fprintf(w, "  %s index .\n", appname.BinaryName)
	fmt.Fprintf(w, "  %s stats .\n", appname.BinaryName)
	fmt.Fprintf(w, "  %s find_symbol . MySymbol\n", appname.BinaryName)
	fmt.Fprintf(w, "  %s serve\n", appname.BinaryName)
}

func formatCommandExample(ex string) string {
	// Keep examples stable in source while still respecting renames of the binary.
	if ex == "codegraph" {
		return appname.BinaryName
	}
	if strings.HasPrefix(ex, "codegraph ") {
		return appname.BinaryName + ex[len("codegraph"):]
	}
	return ex
}

func formatCommandUsageLine(line, canonicalName, displayName string) string {
	if canonicalName == "" || displayName == "" || canonicalName == displayName {
		return line
	}
	// Only rewrite the top-level command token to match the invoked name.
	prefix := "  " + canonicalName
	if line == prefix || strings.HasPrefix(line, prefix+" ") {
		return "  " + displayName + line[len(prefix):]
	}
	return line
}

func printCommandHelp(w io.Writer, cmd *command, invokedName string) {
	displayName := strings.TrimSpace(invokedName)
	if displayName == "" {
		displayName = cmd.name
	}
	fmt.Fprintf(w, "%s %s\n", appname.BinaryName, displayName)
	if cmd.description != "" {
		fmt.Fprintf(w, "%s\n", cmd.description)
	}
	aliases := make([]string, 0, len(cmd.aliases)+1)
	if cmd.name != displayName {
		aliases = append(aliases, cmd.name)
	}
	for _, a := range cmd.aliases {
		if a != "" && a != displayName {
			aliases = append(aliases, a)
		}
	}
	if len(aliases) > 0 {
		fmt.Fprintf(w, "Aliases: %s\n", strings.Join(aliases, ", "))
	}

	fmt.Fprintln(w, "\nUsage:")
	if len(cmd.usageLines) > 0 {
		for _, line := range cmd.usageLines {
			fmt.Fprintln(w, formatCommandUsageLine(line, cmd.name, displayName))
		}
	} else {
		fmt.Fprintf(w, "  %s %s\n", appname.BinaryName, displayName)
	}

	if len(cmd.flags) > 0 {
		fmt.Fprintln(w, "\nFlags:")
		for _, f := range cmd.flags {
			if f.description != "" {
				fmt.Fprintf(w, "  %s  - %s\n", f.name, f.description)
			} else {
				fmt.Fprintf(w, "  %s\n", f.name)
			}
		}
	}

	if len(cmd.examples) > 0 {
		fmt.Fprintln(w, "\nExamples:")
		for _, ex := range cmd.examples {
			fmt.Fprintf(w, "  %s\n", formatCommandExample(ex))
		}
	}
}

// addGraphLimitations adds the persisted graph's limitations to a relationship
// command's JSON, under the same `limitations` key and shape the MCP tools use.
// Nothing is added for a call-capable graph, so its output is unchanged.
func addGraphLimitations(ctx context.Context, st *store.Store, repoID int64, payload map[string]any) error {
	limitations, err := st.GraphLimitations(ctx, repoID)
	if err != nil {
		return err
	}
	if len(limitations) > 0 {
		payload["limitations"] = limitations
	}
	return nil
}
