package config

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/isink17/codegraph/internal/platform"
)

const fileName = "config.json"
const ignoreFileName = ".codegraphignore"
const RepoArtifactsDir = ".codegraph"
const RepoDBDir = "repo"
const repoDBExcludePattern = "codegraph.sqlite*"
const repoDBV2ExcludePattern = "codegraph.v2.sqlite*"
const centralDBV2ExcludePattern = "codegraph.v2-*.sqlite*"

const repoArtifactsExcludePattern = RepoArtifactsDir + "/**"

var HardcodedSkips = []string{".git", RepoArtifactsDir, "node_modules", ".next", ".nuxt", ".svelte-kit", ".turbo", ".pnpm-store", ".yarn", ".parcel-cache"}
var DefaultExcludes = []string{repoArtifactsExcludePattern, ".codegraph-home/**", ".codegraph-home2/**", ".gocache/**", ".gomodcache/**", ".tmp/**", "vendor/**", "dist/**", "build/**", "coverage/**", "out/**", ".cache/**", repoDBExcludePattern, repoDBV2ExcludePattern, centralDBV2ExcludePattern}

type Config struct {
	DefaultLogLevel      string        `json:"default_log_level"`
	DefaultExcludes      []string      `json:"default_excludes"`
	DefaultLanguages     []string      `json:"default_languages"`
	WatchDebounce        time.Duration `json:"watch_debounce"`
	DBDir                string        `json:"db_dir"`
	CacheDir             string        `json:"cache_dir"`
	DBPerformanceProfile string        `json:"db_performance_profile"`
}

type EmbeddingConfig struct {
	Enabled    bool   `json:"enabled"`
	Provider   string `json:"provider"`   // "ollama" (default when enabled)
	Model      string `json:"model"`      // default: nomic-embed-text
	BaseURL    string `json:"base_url"`   // default: http://localhost:11434
	Dimensions int    `json:"dimensions"` // default: 768
}

type AgentConfig struct {
	Enabled bool   `json:"enabled"`
	Model   string `json:"model"`    // default: llama3.2
	BaseURL string `json:"base_url"` // default: http://localhost:11434
}

type RepoConfig struct {
	Include          []string        `json:"include"`
	Exclude          []string        `json:"exclude"`
	Languages        []string        `json:"languages"`
	WatchDebounce    time.Duration   `json:"watch_debounce"`
	SemanticMaxTerms int             `json:"semantic_max_terms"`
	MaxFileSizeBytes int64           `json:"max_file_size_bytes"`
	ParseErrorPolicy string          `json:"parse_error_policy"`
	Embedding        EmbeddingConfig `json:"embedding"`
	Agent            AgentConfig     `json:"agent"`
}

func Default() (Config, error) {
	paths, err := platform.DefaultPaths()
	if err != nil {
		return Config{}, err
	}
	return Config{
		DefaultLogLevel:      "info",
		DefaultExcludes:      DefaultExcludes,
		DefaultLanguages:     []string{"go"},
		WatchDebounce:        750 * time.Millisecond,
		DBDir:                RepoDBDir,
		CacheDir:             paths.CacheDir,
		DBPerformanceProfile: "balanced",
	}, nil
}

func ConfigPath() (string, error) {
	paths, err := platform.DefaultPaths()
	if err != nil {
		return "", err
	}
	return filepath.Join(paths.ConfigDir, fileName), nil
}

func RepoConfigPath(repoRoot string) string {
	return filepath.Join(repoRoot, RepoArtifactsDir, "config.json")
}

func Load() (Config, error) {
	defaults, err := Default()
	if err != nil {
		return Config{}, err
	}
	paths, err := platform.DefaultPaths()
	if err != nil {
		return Config{}, err
	}
	path, err := ConfigPath()
	if err != nil {
		return Config{}, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return defaults, nil
	}
	if err != nil {
		return Config{}, err
	}
	cfg := defaults
	if err := json.Unmarshal(data, &cfg); err != nil {
		return Config{}, err
	}
	if cfg.DBDir == "" {
		cfg.DBDir = defaults.DBDir
	}
	if isLegacyGlobalDBDir(cfg.DBDir, paths) {
		cfg.DBDir = RepoDBDir
	}
	if cfg.CacheDir == "" {
		cfg.CacheDir = defaults.CacheDir
	}
	if cfg.DefaultLogLevel == "" {
		cfg.DefaultLogLevel = defaults.DefaultLogLevel
	}
	if len(cfg.DefaultExcludes) == 0 {
		cfg.DefaultExcludes = defaults.DefaultExcludes
	}
	if len(cfg.DefaultLanguages) == 0 {
		cfg.DefaultLanguages = defaults.DefaultLanguages
	}
	if cfg.WatchDebounce == 0 {
		cfg.WatchDebounce = defaults.WatchDebounce
	}
	if cfg.DBPerformanceProfile == "" {
		cfg.DBPerformanceProfile = defaults.DBPerformanceProfile
	}
	return cfg, nil
}

func IsRepoDBDir(dbDir string) bool {
	return strings.EqualFold(strings.TrimSpace(dbDir), RepoDBDir)
}

func RepoDBExcludePattern() string {
	return repoDBExcludePattern
}

func RepoDBExcludePatterns() []string {
	return []string{repoDBExcludePattern, repoDBV2ExcludePattern, centralDBV2ExcludePattern}
}

func isLegacyGlobalDBDir(dbDir string, paths platform.Paths) bool {
	cleaned := strings.TrimSpace(dbDir)
	if cleaned == "" {
		return false
	}
	legacy := filepath.Join(paths.DataDir, "db")
	return strings.EqualFold(filepath.Clean(cleaned), filepath.Clean(legacy))
}

func SaveIfMissing(cfg Config) (string, bool, error) {
	path, err := ConfigPath()
	if err != nil {
		return "", false, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", false, err
	}
	if _, err := os.Stat(path); err == nil {
		return path, false, nil
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return "", false, err
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return "", false, err
	}
	return path, true, nil
}

// ErrMalformedRepoConfig wraps a repository config.json that is not valid
// JSON, which is also how a file caught mid-write reads.
var ErrMalformedRepoConfig = errors.New("malformed repository config")

// ErrRepoConfigBusy marks a Windows sharing violation while an atomic config
// replacement is still in progress. Callers may retry only this condition.
var ErrRepoConfigBusy = errors.New("repository config busy")

func busyOr(err error) error {
	if sharingViolation(err) {
		return fmt.Errorf("%w: %w", ErrRepoConfigBusy, err)
	}
	return err
}

func LoadRepo(repoRoot string) (RepoConfig, error) {
	cfg := RepoConfig{
		SemanticMaxTerms: 8,
		MaxFileSizeBytes: 8 * 1024 * 1024,
		ParseErrorPolicy: "fail_fast",
	}
	path := RepoConfigPath(repoRoot)
	data, err := os.ReadFile(path)
	cg160Diag("repo-config-read", path, err, err, nil)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		classified := busyOr(err)
		cg160Diag("repo-config-error-return", path, err, classified, nil)
		return RepoConfig{}, classified
	}
	if errors.Is(err, os.ErrNotExist) {
		cg160Diag("repo-config-missing-branch", path, err, nil, nil)
	}
	if err == nil {
		if err := json.Unmarshal(data, &cfg); err != nil {
			if _, ok := errors.AsType[*json.SyntaxError](err); ok {
				classified := fmt.Errorf("%w: %w", ErrMalformedRepoConfig, err)
				cg160Diag("repo-config-json-error-return", path, err, classified, nil)
				return RepoConfig{}, classified
			}
			cg160Diag("repo-config-json-error-return", path, err, err, nil)
			return RepoConfig{}, err
		}
	}
	if cfg.SemanticMaxTerms == 0 {
		cfg.SemanticMaxTerms = 8
	}
	if cfg.MaxFileSizeBytes == 0 {
		cfg.MaxFileSizeBytes = 8 * 1024 * 1024
	}
	switch strings.ToLower(strings.TrimSpace(cfg.ParseErrorPolicy)) {
	case "", "fail_fast":
		cfg.ParseErrorPolicy = "fail_fast"
	case "best_effort":
		cfg.ParseErrorPolicy = "best_effort"
	default:
		cfg.ParseErrorPolicy = "fail_fast"
	}
	ignorePatterns, err := loadIgnorePatterns(repoRoot)
	if err != nil {
		cg160Diag("loadrepo-ignore-error-return", filepath.Join(repoRoot, ignoreFileName), err, err, nil)
		return RepoConfig{}, err
	}
	if len(ignorePatterns) > 0 {
		cfg.Exclude = append(cfg.Exclude, ignorePatterns...)
	}
	cg160Diag("loadrepo-success-return", filepath.Join(repoRoot, ignoreFileName), nil, nil, nil)
	return cfg, nil
}

func loadIgnorePatterns(repoRoot string) ([]string, error) {
	path := filepath.Join(repoRoot, ignoreFileName)
	f, err := os.Open(path)
	cg160Diag("ignore-os-open", path, err, err, f)
	if errors.Is(err, os.ErrNotExist) {
		cg160Diag("ignore-missing-return", path, err, nil, nil)
		return nil, nil
	}
	if err != nil {
		classified := busyOr(err)
		cg160Diag("ignore-open-error-return", path, err, classified, nil)
		return nil, classified
	}
	defer f.Close()

	var patterns []string
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		patterns = append(patterns, line)
	}
	if err := scanner.Err(); err != nil {
		classified := busyOr(err)
		cg160Diag("ignore-scan-error-return", path, err, classified, f)
		return nil, classified
	}
	cg160Diag("ignore-success-return", path, nil, nil, f)
	return patterns, nil
}
