package indexer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	pathpkg "path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/isink17/codegraph/internal/config"
	"github.com/isink17/codegraph/internal/embedding"
	"github.com/isink17/codegraph/internal/githistory"
	"github.com/isink17/codegraph/internal/graph"
	"github.com/isink17/codegraph/internal/parser"
	"github.com/isink17/codegraph/internal/parser/terraform"
	"github.com/isink17/codegraph/internal/platform"
	"github.com/isink17/codegraph/internal/store"
)

type Options struct {
	RepoRoot  string
	Force     bool
	Include   []string
	Exclude   []string
	Languages []string
	GitBase   string
	Paths     []string
	ScanKind  string
	// NoHistory skips Git history enrichment and records it as disabled.
	NoHistory bool
}

type Indexer struct {
	store    *store.Store
	registry *parser.Registry
	embedder embedding.Embedder
}

type fileTask struct {
	path         string
	rel          string
	info         fs.FileInfo
	adapter      parser.Adapter
	language     string
	swiftModule  string
	swiftPackage string
	swiftProject bool
}

type fileResult struct {
	task       fileTask
	action     string
	hash       string
	parsed     graph.ParsedFile
	err        error
	parseErr   string
	processDur time.Duration
	readDur    time.Duration
	hashDur    time.Duration
	parseDur   time.Duration
}

type scanRepositoryMetadata struct {
	composer        phpComposerPSR4Discovery
	composerChanged bool
	swiftModules    swiftModuleMap
	goModules       []store.GoModuleEvidence
	manifestChanged bool
}

func New(s *store.Store, registry *parser.Registry, embedder embedding.Embedder) *Indexer {
	if embedder == nil {
		embedder = embedding.NewNoop()
	}
	// Freshness on this store judges stored provenance against the parsers
	// this indexer would write with.
	if s != nil && registry != nil {
		s.SetParserProfiles(registry.LanguageProfiles())
	}
	return &Indexer{store: s, registry: registry, embedder: embedder}
}

// Registry exposes the immutable parser set so read-only snapshot operations
// can build isolated indexes with exactly the same parser capabilities.
func (i *Indexer) Registry() *parser.Registry { return i.registry }

func (i *Indexer) SupportedLanguages() []parser.LanguageSupport {
	return i.registry.SupportedLanguages()
}

func (i *Indexer) LanguageCapabilities() []parser.LanguageCapability {
	return i.registry.Capabilities()
}

func (i *Indexer) LanguageExtensionCollisions() []parser.ExtensionCollision {
	return i.registry.ExtensionCollisions()
}

func languageAllowed(allowed []string, language string) bool {
	return len(allowed) == 0 || slices.Contains(allowed, language)
}

// languagesForCandidatePaths applies the same admission rules as the scan
// producer before identifying parser languages that a path-scoped run can
// mutate. Missing paths are intentional watcher deletions, not profile work.
func languagesForCandidatePaths(repoRoot string, paths, include, exclude []string, registry *parser.Registry) map[string]struct{} {
	languages := make(map[string]struct{}, len(paths))
	for _, rel := range paths {
		if shouldIgnorePath(rel, exclude) || shouldSkipFile(rel, include, exclude) {
			continue
		}
		if info, err := candidateFileInfo(filepath.Join(repoRoot, rel)); err != nil || info == nil {
			continue
		}
		if adapter := registry.AdapterFor(rel); adapter != nil {
			languages[adapter.Language()] = struct{}{}
		}
	}
	return languages
}

// discoverScanRepositoryMetadata gathers repository-level facts used by both
// candidate planning and file processing. Store fingerprints are read in the
// same order as discovery; callers decide how a changed fingerprint affects
// the scan plan.
func discoverScanRepositoryMetadata(ctx context.Context, s *store.Store, repoRoot string, repoID int64) (scanRepositoryMetadata, error) {
	composer, err := discoverPHPComposerPSR4(repoRoot)
	if err != nil {
		return scanRepositoryMetadata{}, err
	}
	previousComposerFingerprint, composerFingerprintKnown, err := s.PHPComposerPSR4Fingerprint(ctx, repoID)
	if err != nil {
		return scanRepositoryMetadata{}, err
	}
	swiftModules, err := discoverSwiftModules(repoRoot)
	if err != nil {
		return scanRepositoryMetadata{}, err
	}
	goModules, err := store.DiscoverGoModuleEvidence(repoRoot)
	if err != nil {
		return scanRepositoryMetadata{}, err
	}
	previousFingerprint, fingerprintKnown, err := s.SwiftPMManifestFingerprint(ctx, repoID)
	if err != nil {
		return scanRepositoryMetadata{}, err
	}
	return scanRepositoryMetadata{
		composer:        composer,
		composerChanged: !composerFingerprintKnown || previousComposerFingerprint != composer.Fingerprint,
		swiftModules:    swiftModules,
		goModules:       goModules,
		manifestChanged: !fingerprintKnown || previousFingerprint != swiftModules.fingerprint,
	}, nil
}

func (i *Indexer) Index(ctx context.Context, opts Options) (store.ScanSummary, error) {
	return i.runScan(ctx, opts)
}

func (i *Indexer) Update(ctx context.Context, opts Options) (store.ScanSummary, error) {
	if opts.ScanKind == "" {
		opts.ScanKind = "update"
	}
	return i.runScan(ctx, opts)
}

func (i *Indexer) runScan(ctx context.Context, opts Options) (store.ScanSummary, error) {
	// Deliberately the first statement in the run: Options.Paths is
	// caller-controlled, and a candidate that escapes RepoRoot must be refused
	// before this repository's config is read, before its repo row is touched,
	// before BeginScan, and before any candidate is stat'ed or read. A refused
	// run leaves the database byte-identical.
	candidatePaths, err := containCandidates(opts.RepoRoot, opts.Paths)
	if err != nil {
		return store.ScanSummary{}, err
	}
	releaseScan, err := i.store.AcquireRepositoryScan(ctx, opts.RepoRoot)
	if err != nil {
		return store.ScanSummary{}, err
	}
	defer releaseScan()
	// HEAD is read before the first read of the tree (repository config,
	// manifests, the walk), so head_at_start bounds everything the scan saw.
	// A Git read writes nothing, so a refused run still leaves the database
	// untouched.
	headAtStart := scanHead(ctx, opts.RepoRoot)
	if scanStartHook != nil {
		scanStartHook()
	}
	repoCfg, err := config.LoadRepo(opts.RepoRoot)
	if err != nil {
		return store.ScanSummary{}, err
	}
	// An override equal to the repository's own configuration walks the same
	// files; any other override narrows or widens what a full walk covers.
	filtered := (len(opts.Include) > 0 && !slices.Equal(opts.Include, repoCfg.Include)) ||
		(len(opts.Exclude) > 0 && !slices.Equal(opts.Exclude, repoCfg.Exclude)) ||
		(len(opts.Languages) > 0 && !slices.Equal(opts.Languages, repoCfg.Languages))
	if len(opts.Include) == 0 {
		opts.Include = repoCfg.Include
	}
	if len(opts.Exclude) == 0 {
		opts.Exclude = repoCfg.Exclude
	}
	if len(opts.Languages) == 0 {
		opts.Languages = repoCfg.Languages
	}
	// A known repository is resolved read-only: UpsertRepo rewrites root_path
	// and updated_at, and the refusals below must leave the database byte
	// identical. An unknown repository has no markers or profiles to refuse, so
	// it is created here; a known one is touched after both plans pass.
	repo, repoKnown, err := i.store.FindRepo(ctx, opts.RepoRoot)
	if err != nil {
		return store.ScanSummary{}, err
	}
	if !repoKnown {
		if repo, err = i.store.UpsertRepo(ctx, opts.RepoRoot); err != nil {
			return store.ScanSummary{}, err
		}
	}
	previousScans, err := i.store.ListScans(ctx, repo.ID, 1, 0)
	if err != nil {
		return store.ScanSummary{}, err
	}
	repairGraph := len(previousScans) > 0 && previousScans[0].Status != "completed"
	scanKind := opts.ScanKind
	if scanKind == "" {
		scanKind = "index"
	}
	// Read before any later step rewrites candidatePaths (manifest change,
	// profile expansion): it is the caller's request, not the expanded plan.
	fullIndexRequest := len(candidatePaths) == 0 && scanKind != "update"
	metadata, err := discoverScanRepositoryMetadata(ctx, i.store, opts.RepoRoot, repo.ID)
	if err != nil {
		return store.ScanSummary{}, err
	}
	composer := metadata.composer
	composerChanged := metadata.composerChanged
	swiftModules := metadata.swiftModules
	goModules := metadata.goModules
	manifestChanged := metadata.manifestChanged
	if manifestChanged {
		candidatePaths = nil
	}
	pathScoped := len(candidatePaths) > 0
	// Which languages a path-scoped run could mutate. Profile convergence is
	// language-scoped, so a Go-only flush must not be refused because Java is
	// still on an older parser.
	//
	// The same admission rules the producer applies below decide membership: a
	// candidate the scan would skip, or one that no longer exists on disk (a
	// watcher flush of deletions), cannot create a mixed graph, and refusing
	// such a flush would stall the watcher over files it was only going to
	// retire.
	candidateLanguages := languagesForCandidatePaths(opts.RepoRoot, candidatePaths, opts.Include, opts.Exclude, i.registry)

	// ------------------------------------------------------------------
	// Parser-profile safety.
	//
	// Deliberately before BeginScan: a refused downgrade must leave the
	// database byte-identical, and the cheapest way to guarantee that is to
	// decide before any row -- scan bookkeeping included -- is written.
	//
	// Profile planning precedes change detection because it decides which
	// unchanged files this run must parse again.
	// ------------------------------------------------------------------
	currentProfiles := i.registry.LanguageProfiles()
	profileGroups, err := i.store.FileParserProfileGroups(ctx, repo.ID)
	if err != nil {
		return store.ScanSummary{}, err
	}
	affectedLanguage := func(language string) bool {
		if !languageAllowed(opts.Languages, language) {
			return false
		}
		if !pathScoped {
			return true
		}
		_, ok := candidateLanguages[language]
		return ok
	}
	profilePlan, err := planParserProfiles(profileGroups, currentProfiles, affectedLanguage, pathScoped)
	if err != nil {
		return store.ScanSummary{}, err
	}
	semanticEpochs := parser.SemanticEpochs()
	pendingLanguages, err := i.store.ParserSemanticTransitionLanguages(ctx, repo.ID)
	if err != nil {
		return store.ScanSummary{}, err
	}
	pendingTransition := len(pendingLanguages) > 0
	// A custom/test registry may omit production languages. Keep those
	// repository-wide generations for resolver preflights, but do not treat
	// their absent adapter as an upgrade requirement unless files of that
	// language are actually part of this operation.
	semanticLanguages := make([]string, 0, len(currentProfiles))
	for language, profile := range currentProfiles {
		semanticEpochs[language] = profile.SemanticEpoch
		if affectedLanguage(language) {
			semanticLanguages = append(semanticLanguages, language)
		}
	}
	slices.Sort(semanticLanguages)
	semanticCompatibilityAffected := affectedLanguage
	xlangCurrent, err := i.store.CrossLanguageLinksCurrent(ctx, repo.ID)
	if err != nil {
		return store.ScanSummary{}, err
	}
	indexedLanguages, err := i.store.IndexedLanguages(ctx, repo.ID)
	if err != nil {
		return store.ScanSummary{}, err
	}
	if repairGraph || !pathScoped && (scanKind != "update" || !xlangCurrent) {
		semanticCompatibilityAffected = func(language string) bool {
			_, exists := indexedLanguages[language]
			_, pending := pendingLanguages[language]
			return exists || pending
		}
	}
	semanticStale, err := i.store.PlanParserSemanticEpochs(ctx, repo.ID, semanticEpochs, semanticCompatibilityAffected)
	if err != nil {
		return store.ScanSummary{}, err
	}
	if repairGraph || !pathScoped && (scanKind != "update" || !xlangCurrent) {
		for _, language := range semanticStale {
			if !affectedLanguage(language) {
				return store.ScanSummary{}, &store.ParserSemanticError{Reason: store.ErrParserSemanticUpgradeRequired, Language: language, Current: semanticEpochs[language]}
			}
		}
	}
	for _, language := range semanticStale {
		if _, indexed := indexedLanguages[language]; !indexed {
			if _, pending := pendingLanguages[language]; pending && affectedLanguage(language) {
				profilePlan.reparseLanguages[language] = struct{}{}
			}
			continue
		}
		if _, supported := currentProfiles[language]; !supported && affectedLanguage(language) {
			return store.ScanSummary{}, &store.ParserSemanticError{Reason: store.ErrParserSemanticUpgradeRequired, Language: language, Current: semanticEpochs[language]}
		}
		if affectedLanguage(language) {
			profilePlan.reparseLanguages[language] = struct{}{}
		}
	}
	// A parser/profile transition can invalidate edges owned by any language.
	// The resulting repo-wide resolver must therefore preflight every indexed
	// language's semantic marker before the first scan write, including markers
	// outside a path-scoped request.
	semanticTransition := pendingTransition || len(profilePlan.reparseLanguages) > 0
	if semanticTransition || repairGraph {
		allIndexed := func(language string) bool {
			_, ok := indexedLanguages[language]
			_, pending := pendingLanguages[language]
			return ok || pending
		}
		if _, err := i.store.PlanParserSemanticEpochs(ctx, repo.ID, semanticEpochs, allIndexed); err != nil {
			return store.ScanSummary{}, err
		}
	}
	if pathScoped && len(profilePlan.reparseLanguages) > 0 {
		// A parser profile belongs to a language, not one selected file. Expand a
		// path-scoped request to every live file in each selected stale language
		// so the index cannot persist a mixed parser interpretation.
		languages := profilePlan.languages()
		profilePaths, err := i.store.FilePathsForLanguages(ctx, repo.ID, languages)
		if err != nil {
			return store.ScanSummary{}, err
		}
		for _, rel := range profilePaths {
			adapter := i.registry.AdapterFor(rel)
			if shouldIgnorePath(rel, opts.Exclude) || shouldSkipFile(rel, opts.Include, opts.Exclude) || adapter == nil {
				language := languages[0]
				return store.ScanSummary{}, &ParserProfileError{Reason: ErrParserProfileTransitionRequired, Language: language, Current: currentProfiles[language]}
			}
		}
		candidatePaths = append(candidatePaths, profilePaths...)
		slices.Sort(candidatePaths)
		candidatePaths = slices.Compact(candidatePaths)
	}

	// Resolver policy is decided here for the same reason: an unsupported
	// marker refuses before BeginScan or any other write. Languages it returns
	// have edges decided by an older resolver; they are decided again below.
	//
	// A full or forced index resolves the whole repository, and that resolve
	// writes every language's edges whatever --languages selected for parsing.
	// Its policy coverage is therefore every language, so a newer or unreadable
	// marker of an unselected language refuses it too.
	policyAffected := affectedLanguage
	if semanticTransition || repairGraph || (!pathScoped && scanKind != "update") {
		policyAffected = func(string) bool { return true }
	}
	policyStale, err := i.store.PlanResolverPolicies(ctx, repo.ID, policyAffected)
	if err != nil {
		return store.ScanSummary{}, err
	}
	// Every refusal is behind us: only now may a known repository row, or the
	// canonical-path marker of an empty one, be written.
	if semanticTransition {
		if err := i.store.BeginParserSemanticTransitions(ctx, repo.ID, semanticEpochs, profilePlan.languages()); err != nil {
			return store.ScanSummary{}, err
		}
	}
	if repoKnown {
		if repo, err = i.store.UpsertRepo(ctx, opts.RepoRoot); err != nil {
			return store.ScanSummary{}, err
		}
	}
	if err := i.store.EnsureCanonicalRepositoryPaths(ctx, repo.ID, fullIndexRequest); err != nil {
		return store.ScanSummary{}, err
	}

	scope := store.ScanScopeFull
	if pathScoped {
		scope = store.ScanScopePaths
	} else if filtered {
		scope = store.ScanScopeFiltered
	}
	// Asked before the scan writes anything. An index built by an older
	// binary holds symbol tokens under tokenization rules this one does not
	// score against, and an incremental update that re-tokenizes only the
	// changed files would leave the repository half under each. Answering it
	// here, rather than after the scan, is also what keeps a fresh database
	// off the rebuild path: it has no symbols, so it is not stale, and the
	// scan itself writes every token under the current rules.
	tokensStale, err := i.store.SemanticTokensStale(ctx, repo.ID)
	if err != nil {
		return store.ScanSummary{}, fmt.Errorf("semantic token version: %w", err)
	}

	scanID, started, err := i.store.BeginScanWithScope(ctx, repo.ID, scanKind, scope, headAtStart)
	if err != nil {
		return store.ScanSummary{}, err
	}
	summary := store.ScanSummary{RepoID: repo.ID, ScanID: scanID, ParseSamples: make([]string, 0, 20)}
	summary.ParserProfileLanguages = profilePlan.languages()
	summary.LanguageCoverage = map[string]store.LanguageCounts{}
	// Run the existing-files load concurrently with the filesystem walk so
	// the floor cost of a no-op repo-wide update is roughly max(loadMS, walkMS)
	// instead of loadMS+walkMS. Workers block on `existingReady` before
	// reading the resulting map; the FS-walk producer fills the (now
	// larger) `tasks` buffer in parallel. On load failure a monitor goroutine
	// cancels `ctxRun` so the producer/workers drain cleanly.
	var (
		existing       map[string]store.ExistingFileMeta
		loadErr        error
		existingLoadMS int64
	)
	existingLoadStarted := time.Now()
	existingReady := make(chan struct{})
	go func() {
		defer close(existingReady)
		var (
			m   map[string]store.ExistingFileMeta
			err error
		)
		if pathScoped {
			m, err = i.store.ExistingFilesForPaths(ctx, repo.ID, candidatePaths)
		} else {
			m, err = i.store.ExistingFiles(ctx, repo.ID)
		}
		existingLoadMS = time.Since(existingLoadStarted).Milliseconds()
		existing, loadErr = m, err
	}()

	workerCount := runtime.NumCPU()
	if workerCount < 2 {
		workerCount = 2
	}
	if workerCount > 8 {
		workerCount = 8
	}

	ctxRun, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		<-existingReady
		if loadErr != nil {
			cancel()
		}
	}()

	// `tasks` is sized so the FS-walk producer can keep filling while the
	// existing-files load is still in flight. With cap=workerCount*2 the
	// producer would stall on a full channel after ~16 dirents, defeating
	// the overlap on large repos. workerCount*64 (≤512 entries × ~200B
	// per fileTask ≈ ~100KB) keeps peak buffer trivial.
	tasks := make(chan fileTask, workerCount*64)
	results := make(chan fileResult, workerCount*2)
	producerErr := make(chan error, 1)
	walkStart := time.Now()
	missingCap := len(candidatePaths)
	if missingCap > 128 {
		missingCap = 128
	}
	missingCandidatePaths := make([]string, 0, missingCap)

	go func() {
		defer close(tasks)
		if pathScoped {
			for _, rel := range candidatePaths {
				if shouldIgnorePath(rel, opts.Exclude) {
					continue
				}
				if shouldSkipFile(rel, opts.Include, opts.Exclude) {
					continue
				}
				abs := filepath.Join(opts.RepoRoot, rel)
				info, err := candidateFileInfo(abs)
				if err != nil && !os.IsNotExist(err) {
					producerErr <- err
					return
				}
				// A candidate the full walk would skip is retired like a
				// missing one, so both scans leave the same graph behind.
				if info == nil {
					missingCandidatePaths = append(missingCandidatePaths, rel)
					continue
				}
				adapter := i.registry.AdapterFor(rel)
				language := ""
				if adapter != nil {
					language = adapter.Language()
				}
				task := fileTask{
					path:         abs,
					rel:          rel,
					info:         info,
					adapter:      adapter,
					language:     language,
					swiftModule:  swiftModules.moduleFor(rel),
					swiftPackage: swiftModules.packageFor(rel),
					swiftProject: manifestChanged,
				}
				select {
				case tasks <- task:
				case <-ctxRun.Done():
					producerErr <- ctxRun.Err()
					return
				}
			}
			producerErr <- nil
			return
		}

		producerErr <- walkDir(opts.RepoRoot, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if path == opts.RepoRoot {
				return nil
			}
			rel, err := filepath.Rel(opts.RepoRoot, path)
			if err != nil {
				return err
			}
			nativeRel := filepath.Clean(rel)
			logicalRel, err := platform.NativeRelativeToLogical(nativeRel)
			if err != nil {
				return err
			}
			if d.IsDir() && shouldSkipDir(logicalRel, opts.Exclude) {
				return filepath.SkipDir
			}
			if d.IsDir() {
				return nil
			}
			if shouldSkipFile(logicalRel, opts.Include, opts.Exclude) {
				return nil
			}
			info, err := entryFileInfo(path, d)
			if err != nil {
				return err
			}
			if info == nil {
				return nil
			}
			adapter := i.registry.AdapterFor(nativeRel)
			language := ""
			if adapter != nil {
				language = adapter.Language()
			}
			task := fileTask{
				path:         path,
				rel:          logicalRel,
				info:         info,
				adapter:      adapter,
				language:     language,
				swiftModule:  swiftModules.moduleFor(logicalRel),
				swiftPackage: swiftModules.packageFor(logicalRel),
				swiftProject: manifestChanged,
			}
			select {
			case tasks <- task:
				return nil
			case <-ctxRun.Done():
				return ctxRun.Err()
			}
		})
	}()

	var wg sync.WaitGroup
	for range workerCount {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-existingReady
			if loadErr != nil {
				// Drain producer-buffered tasks so the producer's
				// send-side select can observe ctxRun cancellation and exit.
				for range tasks {
				}
				return
			}
			hashLookup := func(rel string) (string, bool, error) {
				return i.store.LookupFileContentHash(ctxRun, repo.ID, rel)
			}
			for task := range tasks {
				prev, hasPrev := existing[task.rel]
				res := processFileTask(ctxRun, task, prev, hasPrev, opts.Force, repoCfg.MaxFileSizeBytes, opts.Languages, repoCfg.ParseErrorPolicy, hashLookup, profilePlan.reparseLanguages)
				select {
				case results <- res:
				case <-ctxRun.Done():
					return
				}
				if res.err != nil {
					return
				}
			}
		}()
	}
	go func() {
		wg.Wait()
		close(results)
	}()

	const metadataBatchSize = 300
	const replaceBatchSize = 20
	// Presence belongs to this scan, not to persisted file metadata. Only
	// results that previously stamped last_scan_id count: skip_only (including
	// denied extensions) and paths filtered out by the walk remain absent.
	seenPaths := make(map[string]struct{})
	touchBatch := make([]store.FileMetadataUpdate, 0, metadataBatchSize)
	parseFailedBatch := make([]store.FileMetadataUpdate, 0, metadataBatchSize)
	// Files present on disk but not indexable under THIS run's configuration or
	// parser. Their old graph is retired rather than left standing; see
	// store.RetireFileGraphsBatch.
	oversizeBatch := make([]store.FileMetadataUpdate, 0, metadataBatchSize)
	// How many files this run retired a REAL graph from, as reported by the
	// store. Not a summary field: it exists only to dispatch the import-index
	// revalidation below, which retirement needs for the same reason deletion
	// does.
	retiredFiles := 0
	replaceBatch := make([]store.ReplaceFileGraphInput, 0, replaceBatchSize)
	changedPathSet := make(map[string]struct{}, 64)
	changedSymbolNameSet := make(map[string]struct{}, 256)
	// Names the repository STOPS declaring in this run. Uniqueness is a
	// repo-wide property, so removing a declaration can make an edge in an
	// untouched file decidable, exactly as adding one can make it undecidable.
	// The new parse cannot mention a vanished name, so it is read off the store
	// before the write that drops it.
	//
	// Only collected for the incremental dispatch below: a full index resolves
	// repo-wide and re-decides everything anyway, so the extra read would be
	// pure cost.
	removedSymbolNameSet := make(map[string]struct{}, 64)
	incrementalResolve := !repairGraph && (pathScoped || scanKind == "update")
	collectRemovedNames := func(paths []string) error {
		if !incrementalResolve || len(paths) == 0 {
			return nil
		}
		names, err := i.store.PreviousSymbolNamesForPaths(ctx, repo.ID, paths)
		if err != nil {
			return err
		}
		for _, name := range names {
			removedSymbolNameSet[name] = struct{}{}
		}
		return nil
	}

	var writeMetadataDur time.Duration
	var writeReplaceDur time.Duration
	var embedDur time.Duration
	var writeStats store.WriteStats

	flushTouch := func() error {
		if len(touchBatch) == 0 {
			return nil
		}
		started := time.Now()
		if err := i.store.TouchFilesMetadataBatch(ctx, repo.ID, scanID, touchBatch); err != nil {
			return err
		}
		summary.WriteTouchFlushes++
		writeMetadataDur += time.Since(started)
		touchBatch = touchBatch[:0]
		return nil
	}
	// flushRetire writes one retirement batch: the file rows keep truthful
	// metadata while the parser-owned graph their previous bytes produced goes
	// away, in a single transaction.
	//
	// collectRemovedNames runs FIRST, exactly as in flushReplace and for the
	// same reason: retiring a declaration changes what the rest of the
	// repository can decide. An edge in an untouched file bound to a retired
	// symbol must be unbound (the store primitive does that), and a name that
	// was ambiguous because two files declared it can become decidable once one
	// of them stops -- which is only discoverable from the names the rows held
	// before they were dropped.
	flushRetire := func(batch *[]store.FileMetadataUpdate, parseState string) error {
		if len(*batch) == 0 {
			return nil
		}
		paths := make([]string, 0, len(*batch))
		for _, update := range *batch {
			paths = append(paths, update.Path)
		}
		if err := collectRemovedNames(paths); err != nil {
			return err
		}
		started := time.Now()
		retired, err := i.store.RetireFileGraphsBatch(ctx, repo.ID, scanID, *batch, parseState, &writeStats)
		if err != nil {
			return err
		}
		writeMetadataDur += time.Since(started)
		// Only a batch that actually removed something, or a file entering
		// the index retired, changed the graph. Re-retiring a file that was
		// already failed or oversize -- a file that fails to parse on every
		// update, an oversize log whose mtime keeps moving -- gives Pass 2
		// nothing to re-decide, and dispatching it anyway would turn every
		// watcher event in such a repository into a repo-wide resolve and
		// test-link pass. A file new to the index, though, owned nothing and
		// still changes a decision: an unparsed .tf or .tofu file may hide a
		// declaration of its Terraform module directory. For the same reason a
		// .tf file leaving a parsed state is dispatched even when it held no
		// counted rows; other languages keep the row-count rule.
		for _, path := range paths {
			prev, had := existing[path]
			entered := !had || terraform.IsTerraformPath(path) && !terraform.IsTFVarsPath(path) &&
				prev.ParseState != store.ParseStateFailed && prev.ParseState != store.ParseStateOversize
			if retired > 0 || entered {
				changedPathSet[path] = struct{}{}
			}
		}
		retiredFiles += retired
		*batch = (*batch)[:0]
		return nil
	}
	flushParseFailed := func() error {
		if len(parseFailedBatch) == 0 {
			return nil
		}
		if err := flushRetire(&parseFailedBatch, store.ParseStateFailed); err != nil {
			return err
		}
		summary.WriteParseFailedFlushes++
		return nil
	}
	// No flush counter of its own: `WriteParseFailedFlushes` is named for parse
	// failures and means exactly that, and the retirement work itself -- the
	// upsert and the graph delete -- is already attributed through `writeStats`
	// by flushRetire.
	flushOversize := func() error {
		return flushRetire(&oversizeBatch, store.ParseStateOversize)
	}
	flushReplace := func() error {
		if len(replaceBatch) == 0 {
			return nil
		}
		// Before the replace, not after: ReplaceFileGraphsBatchWithStats drops the
		// old symbol rows inside its own transaction. One query per batch, so no
		// per-file lookup. A failure here aborts the run before anything is
		// written, and a failure in the write below leaves the collected names
		// unused -- neither can half-apply.
		replacedPaths := make([]string, 0, len(replaceBatch))
		for _, input := range replaceBatch {
			replacedPaths = append(replacedPaths, input.Path)
		}
		if err := collectRemovedNames(replacedPaths); err != nil {
			return err
		}
		started := time.Now()
		result, err := i.store.ReplaceFileGraphsBatchWithSymbolIDs(ctx, repo.ID, scanID, replaceBatch, &writeStats)
		if err != nil {
			return err
		}
		summary.WriteReplaceFlushes++
		writeReplaceDur += time.Since(started)
		if !embedding.IsNoop(i.embedder) {
			embedStarted := time.Now()
			i.embedReplaceBatch(ctx, repo.ID, result, replaceBatch)
			embedDur += time.Since(embedStarted)
		}
		replaceBatch = replaceBatch[:0]
		return nil
	}

	var runErr error
	var taskDur time.Duration
	var taskOtherDur time.Duration
	var readDur time.Duration
	var hashDur time.Duration
	var adapterParseDur time.Duration
	var writeDur time.Duration
	processWallStart := time.Now()
	for res := range results {
		taskDur += res.processDur
		readDur += res.readDur
		hashDur += res.hashDur
		adapterParseDur += res.parseDur
		other := res.processDur - res.readDur - res.hashDur - res.parseDur
		if other > 0 {
			taskOtherDur += other
		}
		summary.FilesSeen++
		coverageLanguage := coverageKey(res.task.language)
		updateLanguageCoverage(summary.LanguageCoverage, coverageLanguage, res.task.rel, store.LanguageCounts{Seen: 1})
		if res.err != nil {
			if runErr == nil {
				runErr = fmt.Errorf("%s: %w", res.task.rel, res.err)
				cancel()
			}
			continue
		}
		if runErr != nil {
			continue
		}
		if !pathScoped && res.action != "skip_only" {
			// Only persisted active paths can appear in the missing-path sweep;
			// new files need no presence entry.
			if _, wasIndexed := existing[res.task.rel]; wasIndexed {
				seenPaths[res.task.rel] = struct{}{}
			}
		}
		switch res.action {
		case "skip_only":
			summary.FilesSkipped++
			updateLanguageCoverage(summary.LanguageCoverage, coverageLanguage, res.task.rel, store.LanguageCounts{Skipped: 1})
		case "mark_seen":
			summary.WriteMarkSeenSkipped++
			updateLanguageCoverage(summary.LanguageCoverage, coverageLanguage, res.task.rel, store.LanguageCounts{Skipped: 1})
			summary.FilesSkipped++
		case "retire_oversize":
			writeStart := time.Now()
			oversizeBatch = append(oversizeBatch, store.FileMetadataUpdate{
				Path:      res.task.rel,
				Language:  res.task.language,
				SizeBytes: res.task.info.Size(),
				// The file was never read, so there is no hash of these bytes
				// to record. Empty is the truthful answer and, unlike the
				// previous content's hash, it cannot later be mistaken for
				// proof that the persisted graph matches what is on disk.
				MtimeUnixNS:         res.task.info.ModTime().UnixNano(),
				ContentHash:         "",
				ParserSemanticEpoch: currentProfiles[res.task.language].SemanticEpoch,
			})
			updateLanguageCoverage(summary.LanguageCoverage, coverageLanguage, res.task.rel, store.LanguageCounts{Skipped: 1})
			if len(oversizeBatch) >= metadataBatchSize {
				if err := flushOversize(); err != nil {
					runErr = err
					cancel()
				}
			}
			writeDur += time.Since(writeStart)
			summary.FilesSkipped++
		case "touch":
			writeStart := time.Now()
			touchBatch = append(touchBatch, store.FileMetadataUpdate{
				Path:                res.task.rel,
				Language:            res.task.language,
				SizeBytes:           res.task.info.Size(),
				MtimeUnixNS:         res.task.info.ModTime().UnixNano(),
				ContentHash:         res.hash,
				ParserSemanticEpoch: currentProfiles[res.task.language].SemanticEpoch,
			})
			updateLanguageCoverage(summary.LanguageCoverage, coverageLanguage, res.task.rel, store.LanguageCounts{Skipped: 1})
			if len(touchBatch) < metadataBatchSize {
				writeDur += time.Since(writeStart)
				summary.FilesSkipped++
				continue
			}
			if err := flushTouch(); err != nil {
				runErr = err
				cancel()
			}
			writeDur += time.Since(writeStart)
			summary.FilesSkipped++
		case "replace":
			writeStart := time.Now()
			// Stamped here and nowhere else: this is the only path that writes
			// the file's graph, so it is the only moment at which the file
			// actually reflects the current parser. A parse failure takes the
			// `parse_failed` branch below and keeps its old provenance rather
			// than claiming a conversion that did not happen.
			replaceProfile := currentProfiles[res.task.language]
			replaceBatch = append(replaceBatch, store.ReplaceFileGraphInput{
				Path:                res.task.rel,
				Language:            res.parsed.Language,
				SizeBytes:           res.task.info.Size(),
				MtimeUnixNS:         res.task.info.ModTime().UnixNano(),
				ContentHash:         res.hash,
				Parsed:              res.parsed,
				ParserProfile:       replaceProfile.ID,
				ParserCallEdges:     replaceProfile.EmitsCallEdges,
				ParserSemanticEpoch: replaceProfile.SemanticEpoch,
			})
			changedPathSet[res.task.rel] = struct{}{}
			for _, sym := range res.parsed.Symbols {
				if sym.Name == "" {
					continue
				}
				changedSymbolNameSet[sym.Name] = struct{}{}
				if sym.QualifiedName != "" {
					changedSymbolNameSet[sym.QualifiedName] = struct{}{}
				}
			}
			// Some scope evidence re-decides bindings without declaring any
			// symbol: a file holding only `App::Service = Other` says a
			// constant's identity moved and declares nothing at all. The names
			// such evidence carries have to join the changed set or nothing
			// downstream reconsiders the bindings it invalidates.
			for _, fact := range res.parsed.Scope.Imports {
				if name := scopeEvidenceInvalidationName(fact); name != "" {
					changedSymbolNameSet[name] = struct{}{}
				}
			}
			// A Kotlin JVM facade owns `Facade.member` spellings like a
			// declaration, and its parts can live in other, unchanged files.
			if name := res.parsed.Scope.JVMFacade.Class; name != "" {
				changedSymbolNameSet[name] = struct{}{}
			}
			summary.FilesChanged++
			summary.FilesIndexed++
			updateLanguageCoverage(summary.LanguageCoverage, coverageLanguage, res.task.rel, store.LanguageCounts{Indexed: 1})
			if len(replaceBatch) >= replaceBatchSize {
				if err := flushReplace(); err != nil {
					runErr = err
					cancel()
				}
			}
			writeDur += time.Since(writeStart)
		case "parse_failed":
			writeStart := time.Now()
			parseFailedBatch = append(parseFailedBatch, store.FileMetadataUpdate{
				Path:                res.task.rel,
				Language:            res.task.language,
				SizeBytes:           res.task.info.Size(),
				MtimeUnixNS:         res.task.info.ModTime().UnixNano(),
				ContentHash:         res.hash,
				ParserSemanticEpoch: currentProfiles[res.task.language].SemanticEpoch,
			})
			summary.ParseErrors++
			summary.ParseSamples = addParseSample(summary.ParseSamples, fmt.Sprintf("%s: %s", res.task.rel, res.parseErr))
			if len(parseFailedBatch) >= metadataBatchSize {
				if err := flushParseFailed(); err != nil {
					runErr = err
					cancel()
				}
			}
			writeDur += time.Since(writeStart)
			summary.FilesSkipped++
			updateLanguageCoverage(summary.LanguageCoverage, coverageLanguage, res.task.rel, store.LanguageCounts{Skipped: 1, ParseFailed: 1})
		}
	}

	if runErr == nil {
		writeStart := time.Now()
		if err := flushReplace(); err != nil {
			runErr = err
			cancel()
		}
		writeDur += time.Since(writeStart)
	}
	if runErr == nil {
		writeStart := time.Now()
		if err := flushTouch(); err != nil {
			runErr = err
			cancel()
		}
		writeDur += time.Since(writeStart)
	}
	if runErr == nil {
		writeStart := time.Now()
		if err := flushParseFailed(); err != nil {
			runErr = err
			cancel()
		}
		writeDur += time.Since(writeStart)
	}
	if runErr == nil {
		writeStart := time.Now()
		if err := flushOversize(); err != nil {
			runErr = err
			cancel()
		}
		writeDur += time.Since(writeStart)
	}

	walkErr := <-producerErr
	// Safe to read existingLoadMS here: the workers' `<-existingReady` happens-
	// before any workers exit, and wg.Wait() (closing `results`) joined them
	// before this consumer-loop returned.
	summary.ExistingLoadMS = existingLoadMS
	summary.WalkMS = time.Since(walkStart).Milliseconds()
	summary.ProcessWallMS = time.Since(processWallStart).Milliseconds()
	summary.TaskMS = taskDur.Milliseconds()
	summary.TaskOtherMS = taskOtherDur.Milliseconds()
	// ParseMS is the time spent parsing file content (adapter parse), excluding read/hash/DB writes.
	summary.ParseMS = adapterParseDur.Milliseconds()
	summary.ReadMS = readDur.Milliseconds()
	summary.HashMS = hashDur.Milliseconds()
	summary.WriteMS = writeDur.Milliseconds()
	summary.WriteMetadataMS = writeMetadataDur.Milliseconds()
	summary.WriteReplaceMS = writeReplaceDur.Milliseconds()
	summary.EmbedMS = embedDur.Milliseconds()
	if writeStats != (store.WriteStats{}) {
		summary.WriteStats = &writeStats
	}
	if (runErr == nil || errors.Is(runErr, context.Canceled)) && walkErr != nil && !errors.Is(walkErr, context.Canceled) {
		runErr = walkErr
	}
	if (runErr == nil || errors.Is(runErr, context.Canceled)) && loadErr != nil {
		runErr = loadErr
	}
	// A caller cancellation can drain the walk without any worker reporting
	// it; the scan must not go on to mark unseen files deleted.
	if runErr == nil {
		runErr = ctx.Err()
	}
	if runErr != nil {
		return summary, i.failScan(ctx, scanID, summary, started, runErr)
	}

	if !pathScoped {
		missingStarted := time.Now()
		// Workers have joined and the walk succeeded. Compare active rows
		// loaded for this scan with its presence facts; unchanged rows need no
		// writes just to protect them from the deletion sweep.
		missingPaths := make([]string, 0)
		for rel := range existing {
			if _, seen := seenPaths[rel]; !seen {
				missingPaths = append(missingPaths, rel)
			}
		}
		slices.Sort(missingPaths)
		deleted, err := i.store.MarkFilesDeletedBatch(ctx, repo.ID, scanID, missingPaths)
		if err != nil {
			return summary, i.failScan(ctx, scanID, summary, started, err)
		}
		summary.MarkMissingMS = time.Since(missingStarted).Milliseconds()
		summary.FilesDeleted = deleted
	}
	if len(missingCandidatePaths) > 0 {
		deleted, err := i.store.MarkFilesDeletedBatch(ctx, repo.ID, scanID, missingCandidatePaths)
		if err != nil {
			return summary, i.failScan(ctx, scanID, summary, started, err)
		}
		summary.FilesDeleted += deleted
	}

	if summary.FilesDeleted > 0 {
		// The purge below removes these files' symbols. Read the names they
		// declared while the rows are still there: a deleted declaration changes
		// uniqueness for edges in files this scan never looked at, and the only
		// key those edges can be found by is the name.
		//
		// Unconditional, unlike the per-batch collection above: this is one
		// query, and a run whose ONLY change is a deletion has no changed path
		// to dispatch on, so without it the resolve below would be skipped
		// entirely -- on a full index as well as on an update.
		removed, err := i.store.PreviousSymbolNamesForDeletedInScan(ctx, repo.ID, scanID)
		if err != nil {
			return summary, i.failScan(ctx, scanID, summary, started, err)
		}
		for _, name := range removed {
			removedSymbolNameSet[name] = struct{}{}
		}
		// A deleted path is evidence too, and a file that declared nothing has
		// no name to be found by. See store.DeletedPathsInScan.
		removedPaths, err := i.store.DeletedPathsInScan(ctx, repo.ID, scanID)
		if err != nil {
			return summary, i.failScan(ctx, scanID, summary, started, err)
		}
		for _, path := range removedPaths {
			changedPathSet[path] = struct{}{}
		}
		if _, err := i.store.PurgeDeletedFileGraphsForScan(ctx, repo.ID, scanID); err != nil {
			return summary, i.failScan(ctx, scanID, summary, started, err)
		}
	}

	// A file that leaves the import index strands every binding that saw
	// through it, and the changed-path passes below cannot find those files --
	// no specifier resolves to it any more, so "the files that can see the
	// changed file" finds nobody. Deletion is the obvious case; retirement is
	// the same event, because a retired file's `file_imports` and
	// scope evidence went with the rest of its graph. Both are rare next to
	// saves. See store/resolver_type_scope.go.
	if summary.FilesDeleted > 0 || retiredFiles > 0 {
		if err := i.store.RevalidateTypeScopeAfterDeletion(ctx, repo.ID); err != nil {
			return summary, i.failScan(ctx, scanID, summary, started, err)
		}
	}
	dependencyPaths := make([]string, 0, len(changedPathSet))
	for path := range changedPathSet {
		dependencyPaths = append(dependencyPaths, path)
	}
	if _, err := i.store.RebuildJVMTypeDependencies(ctx, repo.ID, dependencyPaths); err != nil {
		return summary, i.failScan(ctx, scanID, summary, started, err)
	}

	// ---------------------------------------------------------------------
	// PASS 2 -- relationship resolution.
	//
	// Everything above this line is Pass 1: discover, parse, extract, and
	// persist repository facts (files, symbols, references, imports, unresolved
	// edges, unbound test links), plus deletion/purge of files that went away.
	// Nothing above binds a relationship to a target in another file.
	//
	// Pass 2 therefore runs against a symbol/file table that already contains
	// every file participating in this scan, which is what makes the resulting
	// graph independent of filesystem traversal order, worker completion order,
	// and intra-batch write order. Both relationship kinds are resolved here and
	// scoped identically: repo-wide for a full index, changed-paths plus the
	// changed batch's introduced symbols for an incremental run.
	// ---------------------------------------------------------------------
	resolveStart := time.Now()
	repoWideResolve := false

	// A failed scan may have committed file hashes before relationship resolution.
	// Unchanged bytes on the retry still need that unfinished second pass.
	if len(changedPathSet) == 0 && len(removedSymbolNameSet) == 0 && !semanticTransition && !repairGraph {
		summary.ResolveMS = 0
		summary.ResolveMode = "none"
	} else if incrementalResolve && !semanticTransition {
		// For path-scoped updates (Options.Paths) and incremental update runs, limit edge
		// resolution to the changed files. Full index runs still do repo-wide resolution.
		changedPaths := make([]string, 0, len(changedPathSet))
		for path := range changedPathSet {
			changedPaths = append(changedPaths, path)
		}
		// Correctness: partial runs can introduce symbols that should resolve previously-unresolved
		// edges in other files. Share own-module discovery across path and name passes.
		var stats store.ResolveEdgesForNamesStats
		if len(changedSymbolNameSet) > 0 || len(removedSymbolNameSet) > 0 {
			// OLD union NEW. A declaration arriving under a name and a
			// declaration leaving it are the same event to the resolver -- the
			// name's candidate population changed -- and a rename is both at
			// once, so feeding only one side leaves half of every rename stale.
			names := make([]string, 0, len(changedSymbolNameSet)+len(removedSymbolNameSet))
			for name := range changedSymbolNameSet {
				names = append(names, name)
			}
			for name := range removedSymbolNameSet {
				if _, alsoNew := changedSymbolNameSet[name]; alsoNew {
					continue
				}
				names = append(names, name)
			}
			crossStart := time.Now()
			stats, err = i.store.ResolveEdgesForPathsAndNames(ctx, repo.ID, changedPaths, names)
			if err != nil {
				return summary, i.failScan(ctx, scanID, summary, started, err)
			}
			summary.ResolveMode = "paths+names"
			summary.ResolveCrossFileMS = time.Since(crossStart).Milliseconds()
		} else {
			if _, err := i.store.ResolveEdgesForPathsAndNames(ctx, repo.ID, changedPaths, nil); err != nil {
				return summary, i.failScan(ctx, scanID, summary, started, err)
			}
			summary.ResolveMode = "paths"
		}
		if stats != (store.ResolveEdgesForNamesStats{}) {
			summary.ResolveCrossFile = &stats
			summary.ResolveCrossFileTargets = stats.TargetsSelected
		}
	} else {
		// The policy markers of the stale languages commit with the edges they
		// certify.
		if _, resolveErr := i.store.ResolveEdgesRecordingPolicies(ctx, repo.ID, policyStale); resolveErr != nil {
			return summary, i.failScan(ctx, scanID, summary, started, resolveErr)
		}
		summary.ResolveMode = "repo"
		repoWideResolve = true
	}
	// A repo-wide resolve has just decided every edge with this binary and
	// recorded the policy in the same transaction. Any other mode decided only
	// the changed slice; the stale languages' unchanged edges are decided again
	// here, without parsing, in one transaction with their reference identities
	// and marker.
	if len(policyStale) > 0 {
		if !repoWideResolve {
			policyStart := time.Now()
			err := i.store.RedecideResolverPolicies(ctx, repo.ID, policyStale)
			if summary.ResolveMode == "none" {
				summary.ResolveMode = "resolver_policy"
			} else {
				summary.ResolveMode += "+resolver_policy"
			}
			if err != nil {
				return summary, i.failScan(ctx, scanID, summary, started, err)
			}
			summary.ResolverPolicyMS = time.Since(policyStart).Milliseconds()
			summary.ResolveMS = time.Since(resolveStart).Milliseconds()
		}
		summary.ResolverPolicyLanguages = policyStale
	}
	xlangCurrent, err = i.store.CrossLanguageLinksCurrent(ctx, repo.ID)
	if err != nil {
		return summary, i.failScan(ctx, scanID, summary, started, err)
	}
	// Cross-language edges are a complete derived set. Any parser graph
	// replacement, retirement, or deletion clears the durable currentness marker
	// in the same store transaction; an absent marker also covers legacy
	// databases and incomplete prior scans.
	if repairGraph || !xlangCurrent || len(changedPathSet) > 0 || pathScoped {
		var resolveErr error
		shouldResolve := repairGraph || scanKind != "update" || !pathScoped
		if !shouldResolve && len(candidatePaths) > 0 {
			paths := candidatePaths
			shouldResolve, resolveErr = i.store.CrossLanguageLinksAffectedByPaths(ctx, repo.ID, paths)
		}
		if resolveErr == nil && shouldResolve {
			_, resolveErr = i.store.ResolveCrossLanguageLinks(ctx, repo.ID)
		}
		if resolveErr != nil {
			return summary, i.failScan(ctx, scanID, summary, started, resolveErr)
		}
	}
	// Test links use one canonical repo-wide pass. Unlike edge resolution
	// it is not scoped to the changed batch, because the canonical pass is what
	// guarantees full-index/update parity (a candidate added or deleted outside
	// the batch can change a binding anywhere), and it costs O(test_links) in a
	// fixed number of set-based statements. It also runs for deletion-only
	// updates (removing a production file must re-derive the file-level targets
	// its tests were bound to) and unconditionally on a full `index` run.
	// Only a no-op incremental update skips
	// it, keeping watch loops cheap.
	if repairGraph || scanKind != "update" || len(changedPathSet) > 0 || summary.FilesDeleted > 0 {
		testLinkStart := time.Now()
		testLinkStats, resolveErr := i.store.ResolveTestLinks(ctx, repo.ID)
		if resolveErr != nil {
			return summary, i.failScan(ctx, scanID, summary, started, resolveErr)
		}
		summary.ResolveTestLinksBound = testLinkStats.SymbolsBound
		summary.ResolveTestLinksFileBound = testLinkStats.FilesBound
		summary.ResolveTestLinksMS = time.Since(testLinkStart).Milliseconds()
		summary.ResolveMS = time.Since(resolveStart).Milliseconds()
		if len(changedPathSet) == 0 && len(removedSymbolNameSet) == 0 && !repoWideResolve {
			// Edge resolution did not run; the timings above are the test-link
			// pass alone, and the mode should say so instead of "none". The
			// removed-name condition matches the dispatch above: a deletion-only
			// run DOES resolve, and reporting `test_links` there
			// would deny work that happened.
			if summary.ResolveMode == "resolver_policy" {
				summary.ResolveMode += "+test_links"
			} else {
				summary.ResolveMode = "test_links"
			}
		}
	}
	// Git history runs after the semantic graph is final and reads none of it.
	history, historyMS, err := i.refreshHistory(ctx, repo.ID, opts.RepoRoot, opts.NoHistory)
	if err != nil {
		return summary, i.failScan(ctx, scanID, summary, started, err)
	}
	summary.History = &history
	summary.HistoryMS = historyMS
	summary.DurationMS = time.Since(started).Milliseconds()
	summary.PhaseTimings = []store.ScanPhaseTiming{
		{Phase: "existing_load", MS: summary.ExistingLoadMS},
		{Phase: "walk", MS: summary.WalkMS},
		{Phase: "task", MS: summary.TaskMS},
		{Phase: "task_other", MS: summary.TaskOtherMS},
		{Phase: "read", MS: summary.ReadMS},
		{Phase: "hash", MS: summary.HashMS},
		{Phase: "parse", MS: summary.ParseMS},
		{Phase: "write", MS: summary.WriteMS},
		{Phase: "write_metadata", MS: summary.WriteMetadataMS},
		{Phase: "write_replace", MS: summary.WriteReplaceMS},
		{Phase: "embed", MS: summary.EmbedMS},
		{Phase: "mark_missing", MS: summary.MarkMissingMS},
		{Phase: "resolve_edges", MS: summary.ResolveMS - summary.ResolveTestLinksMS - summary.ResolverPolicyMS},
		{Phase: "resolve_policy", MS: summary.ResolverPolicyMS},
		{Phase: "resolve_test_links", MS: summary.ResolveTestLinksMS},
		{Phase: "history", MS: summary.HistoryMS},
		{Phase: "total", MS: summary.DurationMS},
	}
	summary.FilesTotal = summary.FilesSeen + summary.FilesDeleted
	if summary.FilesTotal > 0 {
		summary.FilesDeletedPct = (float64(summary.FilesDeleted) / float64(summary.FilesTotal)) * 100
	}
	// Every write the scan owns lands before the row is closed: a scan is
	// recorded completed only once nothing after it can still fail.
	if composerChanged {
		if err := i.store.ReconcilePHPComposerPSR4(ctx, repo.ID, phpComposerStoreMappings(composer.Mappings)); err != nil {
			return summary, i.failScan(ctx, scanID, summary, started, err)
		}
		if err := i.store.SetPHPComposerPSR4Fingerprint(ctx, repo.ID, composer.Fingerprint); err != nil {
			return summary, i.failScan(ctx, scanID, summary, started, err)
		}
	}
	if err := i.store.SetSwiftPMManifestFingerprint(ctx, repo.ID, swiftModules.fingerprint); err != nil {
		return summary, i.failScan(ctx, scanID, summary, started, err)
	}
	if err := i.store.ReplaceGoModuleEvidence(ctx, repo.ID, goModules); err != nil {
		return summary, i.failScan(ctx, scanID, summary, started, err)
	}
	// Derived rows only: symbol_tokens is rewritten from the symbols already
	// in the database, so nothing is re-read, re-parsed or re-resolved. It
	// runs before the scan row is closed, with the rest of the writes the
	// scan owns, so an interrupted run leaves the stored version untouched
	// and the next run does it again.
	if tokensStale {
		refreshed, err := i.store.RefreshSemanticTokens(ctx, repo.ID)
		if err != nil {
			return summary, i.failScan(ctx, scanID, summary, started, fmt.Errorf("refresh semantic tokens: %w", err))
		}
		summary.SemanticTokensRefreshed = refreshed
	} else if err := i.store.MarkSemanticTokensCurrent(ctx, repo.ID); err != nil {
		return summary, i.failScan(ctx, scanID, summary, started, fmt.Errorf("record semantic token version: %w", err))
	}
	summary.HeadAtFinish = scanHead(ctx, opts.RepoRoot)
	if semanticTransition {
		if err := i.store.CompleteScanWithParserSemanticEpochs(ctx, scanID, summary, started, repo.ID, semanticEpochs, semanticLanguages); err != nil {
			return summary, i.failScan(ctx, scanID, summary, started, err)
		}
	} else {
		if err := i.store.StampParserSemanticEpochs(ctx, repo.ID, semanticEpochs, semanticLanguages); err != nil {
			return summary, i.failScan(ctx, scanID, summary, started, err)
		}
		if err := i.store.CompleteScan(ctx, scanID, summary, started, "completed", ""); err != nil {
			return summary, i.failScan(ctx, scanID, summary, started, err)
		}
	}
	return summary, nil
}

// scanStartHook, when set by a test, runs right after head_at_start is read
// and before any other read of the tree.
var scanStartHook func()

// scanHeadTimeout bounds each HEAD read recorded on a scan row.
const scanHeadTimeout = 2 * time.Second

// scanHead reads HEAD for scan coverage evidence. Any failure (no Git, not a
// repository, no commit yet, timeout) records "", which reads as unknown.
func scanHead(ctx context.Context, root string) string {
	ctx, cancel := context.WithTimeout(ctx, scanHeadTimeout)
	defer cancel()
	head, err := githistory.Head(ctx, root)
	if err != nil {
		return ""
	}
	return head
}

// scanCloseTimeout bounds recording a failed scan, which runs after the
// scan's own context may already be cancelled.
const scanCloseTimeout = 10 * time.Second

// failScan records scan scanID as failed with cause's text and returns cause,
// joined with any error from recording it. Closing uses a context detached
// from ctx's cancellation, so a cancelled scan is still closed as `failed`
// instead of staying `running`.
func (i *Indexer) failScan(ctx context.Context, scanID int64, summary store.ScanSummary, started time.Time, cause error) error {
	closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), scanCloseTimeout)
	defer cancel()
	summary.HeadAtFinish = "" // recorded for completed scans only
	if err := i.store.CompleteScan(closeCtx, scanID, summary, started, "failed", cause.Error()); err != nil {
		return errors.Join(cause, fmt.Errorf("record failed scan %d: %w", scanID, err))
	}
	return cause
}

func addParseSample(samples []string, sample string) []string {
	samples = append(samples, sample)
	slices.Sort(samples)
	if len(samples) > 20 {
		samples = samples[:20]
	}
	return samples
}

func processFileTask(ctx context.Context, task fileTask, prev store.ExistingFileMeta, hasPrev bool, force bool, maxFileSizeBytes int64, allowedLanguages []string, parseErrorPolicy string, hashLookup func(rel string) (string, bool, error), reparseLanguages map[string]struct{}) fileResult {
	result := fileResult{task: task}
	started := time.Now()
	defer func() {
		result.processDur = time.Since(started)
	}()

	if shouldSkipIndexByExtension(task.rel) {
		result.action = "skip_only"
		return result
	}

	if len(allowedLanguages) > 0 && task.language != "" && !slices.Contains(allowedLanguages, task.language) {
		if hasPrev {
			result.action = "mark_seen"
		} else {
			result.action = "skip_only"
		}
		return result
	}
	// A parser-profile change is a semantic input change: the bytes on disk mean
	// something different to this binary than they did to the one that indexed
	// them, so size/mtime/hash equality no longer proves the persisted graph is
	// current. Scoped to the languages the plan actually flagged, so an
	// unrelated language keeps its incremental fast paths.
	if task.language != "" && len(reparseLanguages) > 0 {
		if _, stale := reparseLanguages[task.language]; stale {
			force = true
		}
	}
	if task.language == "swift" && task.swiftProject {
		force = true
	}
	// Recorded under another adapter, or none (a language the indexing binary
	// did not support). A missing adapter keeps the row, as profile planning does.
	if hasPrev && task.language != "" && prev.Language != task.language {
		force = true
	}
	// Eligibility under THIS run's configuration, decided before change
	// detection rather than after it. The size cap is a property of the run,
	// not of the file, so "nothing about the file changed" is not an answer to
	// "is this file indexable now".
	oversizeNow := maxFileSizeBytes > 0 && task.info.Size() > maxFileSizeBytes
	// Does the persisted graph describe the bytes on disk? Only a prior state
	// that actually produced a graph from them says yes. A file previously
	// skipped as oversize, failed under best_effort, or marked pending by a
	// incomplete prior scan says no, and must be re-evaluated even when its size and
	// mtime are byte-identical -- otherwise raising the cap, fixing a parser, or
	// retrying an incomplete scan never reaches it.
	priorDescribesBytes := hasPrev && store.ParseStateDescribesCurrentBytes(prev.ParseState)
	unchangedOnDisk := hasPrev && prev.SizeBytes == task.info.Size() && prev.MtimeUnixNS == task.info.ModTime().UnixNano()

	// The size cap is answered before change detection, because it is the one
	// question whose answer can flip while the file does not move at all.
	if oversizeNow {
		if unchangedOnDisk && !force && prev.ParseState == store.ParseStateOversize {
			// Still over the cap, still holding no parser-owned graph, and
			// nothing on disk moved. This is why the state is tracked at all:
			// a repository full of huge files must not be read or hashed on
			// every no-op update to rediscover that they are still huge.
			result.action = "mark_seen"
			return result
		}
		// Either the file just became oversize, or it moved while staying
		// oversize. No parser saw these bytes, so whatever it used to declare
		// is not a description of them: retire the graph and record truthful
		// metadata. Deliberately before the read below -- an oversize file is
		// never read, on this scan or any other.
		result.action = "retire_oversize"
		return result
	}
	if unchangedOnDisk && !force && priorDescribesBytes {
		result.action = "mark_seen"
		return result
	}
	// Otherwise fall through and parse. When the file did not move, what
	// changed is the configuration or the parser.

	hash := ""
	var content []byte
	var err error
	if task.adapter == nil {
		hashStarted := time.Now()
		hash, err = hashFile(task.path)
		if err != nil {
			result.err = err
			return result
		}
		result.hashDur = time.Since(hashStarted)
	} else {
		readStarted := time.Now()
		content, err = readFile(task.path)
		if err != nil {
			result.err = err
			return result
		}
		result.readDur = time.Since(readStarted)
		hashStarted := time.Now()
		hash = hashContent(content)
		result.hashDur = time.Since(hashStarted)
	}
	result.hash = hash
	// The hash short-circuit is only valid when the persisted graph came from a
	// successful parse: a best-effort failure stores the FAILING content's hash,
	// so trusting it here would make an equal hash mean "already converged" and
	// deny the file its retry forever.
	if hasPrev && !force && priorDescribesBytes && hashLookup != nil {
		prevHash, ok, err := hashLookup(task.rel)
		if err != nil {
			result.err = err
			return result
		}
		if ok && prevHash == hash {
			result.action = "touch"
			return result
		}
	}

	parsed := graph.ParsedFile{Language: task.language}
	if task.adapter != nil {
		parseStarted := time.Now()
		parsePath := task.path
		if task.language == "typescript" || task.language == "svelte" {
			parsePath = task.rel
		}
		parsed, err = task.adapter.Parse(ctx, parsePath, content)
		result.parseDur = time.Since(parseStarted)
		if err != nil {
			if parseErrorPolicy == "best_effort" {
				result.action = "parse_failed"
				result.parseErr = err.Error()
				return result
			}
			result.err = err
			return result
		}
	}
	if parsed.Language == "" {
		parsed.Language = task.language
	}
	if parsed.Language == "swift" {
		parsed.Scope.Package = task.swiftPackage
		parsed.Scope.ModulePath = task.swiftModule
	}
	result.parsed = parsed
	result.action = "replace"
	return result
}

// walkDir is filepath.WalkDir, indirected so tests can inject a deterministic
// traversal failure. A failure here means the scan cannot know what the
// repository contains, so it must reach the caller as an error rather than a
// shorter successful scan.
//
// Production never assigns to it. Tests that do must not run in parallel with
// any other test in this package that indexes.
var walkDir = filepath.WalkDir

// readFile is os.ReadFile, indirected for the same reason as walkDir: tests
// assert that a still-oversize no-op scan does not read the file at all, and
// the only honest way to prove that is to count the reads.
//
// Production never assigns to it.
var readFile = os.ReadFile

// entryFileInfo returns the FileInfo the file pipeline should use for entry
// `d`, or (nil, nil) when the entry is one the scan deliberately skips.
//
// Only regular files are repository content. Everything else is skipped by an
// explicit rule rather than carried into the pipeline, because the pipeline
// reads whatever it is handed: a directory made hashFile return EISDIR
// ("read <path>: is a directory"), and a FIFO would make it block forever.
// A deliberate skip is not a traversal failure — the walk keeps visiting the
// remaining entries either way.
//
// Symlinks are never followed as traversal targets. WalkDir reports a link
// with fs.ModeSymlink and does not descend into it, so before this check a
// link to a directory reached the file pipeline and failed the entire scan on
// EISDIR — one link truncated the repository. Not following also keeps
// traversal inside the repository, makes a self-referential link harmless, and
// keeps one physical file from being indexed under two logical paths. A link
// that cannot be classified at all (broken, looping, unreadable target) is
// skipped for the same reason: under a no-follow policy its target is not
// repository content.
//
// A link whose target is a regular file is still indexed, under its own
// repo-relative path and never the target's — including a target outside the
// repository, whose content then enters the graph at an in-repo logical path.
// That is the pre-existing file-symlink contract and is left as it stands; the
// no-escape rule this phase adds is about traversal, not about content reached
// through a single explicit link. Such an entry is described by the target's
// metadata: d.Info() reports the link's own size and mtime, which silently
// defeats both the max-file-size cap and the size/mtime change check for the
// bytes os.ReadFile actually reads.
//
// A regular file that vanishes between readdir and the lazy lstat behind
// d.Info() is likewise not a traversal failure: it is gone, so the scan is not
// missing anything it should have seen, and the missing-path sweep retires the row.
func entryFileInfo(path string, d fs.DirEntry) (fs.FileInfo, error) {
	switch {
	case d.Type().IsRegular():
		info, err := d.Info()
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		return info, nil
	case d.Type()&fs.ModeSymlink != 0:
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() {
			return nil, nil
		}
		return info, nil
	default:
		return nil, nil
	}
}

// lstat is os.Lstat, indirected so tests can present a path-scoped candidate
// as a FIFO, device or socket without creating one.
//
// Production never assigns to it.
var lstat = os.Lstat

// candidateFileInfo applies entryFileInfo's rule to an explicit candidate path,
// so a path-scoped scan admits exactly the entries the full walk would.
func candidateFileInfo(abs string) (fs.FileInfo, error) {
	info, err := lstat(abs)
	if err != nil {
		return nil, err
	}
	return entryFileInfo(abs, fs.FileInfoToDirEntry(info))
}

func shouldSkipIndexByExtension(relPath string) bool {
	ext := strings.ToLower(filepath.Ext(relPath))
	if ext == "" {
		return false
	}
	_, denied := deniedIndexExtensions[ext]
	return denied
}

var deniedIndexExtensions = map[string]struct{}{
	// Windows build artifacts and debug symbols.
	".exe": {}, ".dll": {}, ".lib": {}, ".exp": {}, ".pdb": {}, ".ilk": {}, ".obj": {}, ".sbr": {}, ".bsc": {}, ".tlb": {}, ".map": {}, ".dmp": {},

	// Archives.
	".7z": {}, ".zip": {}, ".rar": {},

	// Images and binary assets.
	".png": {}, ".jpg": {}, ".jpeg": {}, ".gif": {}, ".bmp": {}, ".tif": {}, ".tiff": {}, ".dds": {}, ".ico": {}, ".cur": {}, ".psd": {}, ".raw": {},

	// Fonts.
	".ttf": {}, ".otf": {}, ".woff": {}, ".woff2": {}, ".eot": {},

	// Audio.
	".mp3": {}, ".wav": {},

	// Video.
	".mp4": {}, ".mkv": {}, ".avi": {}, ".mov": {}, ".wmv": {}, ".webm": {}, ".mpg": {}, ".mpeg": {}, ".m4v": {}, ".flv": {},

	// Game/engine and other binary formats seen in legacy repos.
	".anm": {}, ".dff": {}, ".rpe": {}, ".eff": {}, ".pk": {}, ".dat": {}, ".bin": {}, ".arc": {}, ".bsp": {}, ".bm1": {}, ".pix": {}, ".grp": {},

	// Documents/help.
	".pdf": {}, ".doc": {}, ".pptx": {}, ".chm": {},
}

func hashContent(content []byte) string {
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}

func hashFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func ShouldSkipDir(rel string, excludes []string) bool {
	return shouldSkipDir(rel, excludes)
}

func ShouldSkipFile(rel string, includes, excludes []string) bool {
	return shouldSkipFile(rel, includes, excludes)
}

func ShouldIgnorePath(rel string, excludes []string) bool {
	return shouldIgnorePath(rel, excludes)
}

func shouldSkipDir(rel string, excludes []string) bool {
	base := pathpkg.Base(rel)

	// Always skip hardcoded directories - not overridable.
	for _, skip := range config.HardcodedSkips {
		if base == skip || (runtime.GOOS == "windows" && strings.EqualFold(base, skip)) {
			return true
		}
	}

	// Generic hidden directories can be overridden.
	if strings.HasPrefix(base, ".") {
		return !hasNegationWithin(rel, excludes)
	}

	// Configurable ignores.
	if matchesIgnore(rel, excludes) {
		return !hasNegationWithin(rel, excludes)
	}
	return false
}

func shouldSkipFile(rel string, includes, excludes []string) bool {
	for _, pattern := range config.RepoDBExcludePatterns() {
		if matchPattern(rel, pattern) {
			return true
		}
	}
	if matchesIgnore(rel, excludes) {
		return true
	}
	if len(includes) == 0 {
		return false
	}
	return !matchesAny(rel, includes)
}

func shouldIgnorePath(rel string, excludes []string) bool {
	current := rel
	for current != "." && current != "" {
		if shouldSkipDir(current, excludes) {
			return true
		}
		next := pathpkg.Dir(current)
		if next == current {
			break
		}
		current = next
	}
	return false
}

func matchesAny(path string, globs []string) bool {
	for _, glob := range globs {
		if matchPattern(path, glob) {
			return true
		}
	}
	return false
}

func coverageKey(language string) string {
	normalized := strings.TrimSpace(strings.ToLower(language))
	if normalized == "" {
		return "unknown"
	}
	return normalized
}

func updateLanguageCoverage(coverage map[string]store.LanguageCounts, language string, relPath string, delta store.LanguageCounts) {
	// TODO: per-file callers can precompute extension deltas in a later optimization pass.
	current := coverage[language]
	current.Seen += delta.Seen
	current.Indexed += delta.Indexed
	current.Skipped += delta.Skipped
	current.ParseFailed += delta.ParseFailed

	if language == "unknown" {
		extKey := coverageExtensionKey(relPath)
		if current.Extensions == nil {
			current.Extensions = map[string]store.LanguageCounts{}
		}
		extCounts := current.Extensions[extKey]
		extCounts.Seen += delta.Seen
		extCounts.Indexed += delta.Indexed
		extCounts.Skipped += delta.Skipped
		extCounts.ParseFailed += delta.ParseFailed
		current.Extensions[extKey] = extCounts
	}

	coverage[language] = current
}

func coverageExtensionKey(relPath string) string {
	ext := strings.ToLower(filepath.Ext(relPath))
	if ext == "" {
		return "[no extension]"
	}
	return ext
}

func matchesIgnore(path string, patterns []string) bool {
	ignored := false
	for _, raw := range patterns {
		pattern := strings.TrimSpace(raw)
		if pattern == "" {
			continue
		}
		negated := strings.HasPrefix(pattern, "!")
		if negated {
			pattern = strings.TrimPrefix(pattern, "!")
		}
		if !matchPattern(path, pattern) {
			continue
		}
		if negated {
			ignored = false
		} else {
			ignored = true
		}
	}
	return ignored
}

func hasNegationWithin(dir string, patterns []string) bool {
	dir = strings.Trim(dir, "/")
	if dir == "" || dir == "." {
		return false
	}
	prefix := dir + "/"
	for _, raw := range patterns {
		pattern := strings.TrimSpace(raw)
		if !strings.HasPrefix(pattern, "!") {
			continue
		}
		pattern = strings.TrimPrefix(pattern, "!")
		pattern = strings.TrimPrefix(pattern, "/")
		if pattern == dir || strings.HasPrefix(pattern, prefix) {
			return true
		}
	}
	return false
}

func matchPattern(path, pattern string) bool {
	pattern = strings.TrimSpace(pattern)
	if pattern == "" {
		return false
	}
	pattern = strings.TrimPrefix(pattern, "/")
	if strings.HasSuffix(pattern, "/**") {
		prefix := strings.TrimSuffix(pattern, "/**")
		if path == prefix || strings.HasPrefix(path, prefix+"/") {
			return true
		}
	}
	if ok, _ := pathpkg.Match(pattern, path); ok {
		return true
	}
	if ok, _ := pathpkg.Match(pattern, pathpkg.Base(path)); ok {
		return true
	}
	return false
}

func (i *Indexer) embedReplaceBatch(ctx context.Context, repoID int64, result store.ReplaceFileGraphResult, inputs []store.ReplaceFileGraphInput) {
	totalSyms := 0
	for idx := range inputs {
		if idx >= len(result.FileIDs) || idx >= len(result.SymbolIDs) {
			break
		}
		totalSyms += len(inputs[idx].Parsed.Symbols)
	}
	if totalSyms == 0 {
		return
	}

	texts := make([]string, 0, totalSyms)
	symbolIDs := make([]int64, 0, totalSyms)
	fileIDs := make([]int64, 0, totalSyms)
	for idx, input := range inputs {
		if idx >= len(result.FileIDs) || idx >= len(result.SymbolIDs) {
			break
		}
		fileID := result.FileIDs[idx]
		if fileID == 0 || len(input.Parsed.Symbols) == 0 {
			continue
		}
		for symbolIndex, sym := range input.Parsed.Symbols {
			texts = append(texts, embedding.FormatSymbolText(sym.Kind, sym.QualifiedName, sym.Signature, sym.DocSummary))
			symbolIDs = append(symbolIDs, result.SymbolIDs[idx][symbolIndex])
			fileIDs = append(fileIDs, fileID)
		}
	}
	if len(texts) == 0 {
		return
	}

	const embedChunkSize = 128
	upserts := make([]store.SymbolEmbeddingUpsert, 0, len(texts))
	for start := 0; start < len(texts); start += embedChunkSize {
		end := min(start+embedChunkSize, len(texts))
		vectors, err := i.embedder.EmbedBatch(ctx, texts[start:end])
		if err != nil {
			return // best-effort: don't fail indexing on embedding errors
		}
		for j := range vectors {
			vec := vectors[j]
			if vec == nil {
				continue
			}
			symbolID := symbolIDs[start+j]
			if symbolID == 0 {
				continue
			}
			upserts = append(upserts, store.SymbolEmbeddingUpsert{
				SymbolID: symbolID,
				FileID:   fileIDs[start+j],
				Vector:   vec,
			})
		}
	}
	if len(upserts) == 0 {
		return
	}
	_ = i.store.UpsertSymbolEmbeddingsBatch(ctx, repoID, "", upserts)
}

// scopeEvidenceInvalidationName returns the name one scope-evidence fact must
// contribute to the changed-name set, or "" when the fact declares nothing a
// resolver keys on beyond the symbols its file already declares.
//
// Only the facts that can flip an existing binding on their own belong here.
// A Ruby constant-identity hazard is one: `module App; Service = Other; end`
// declares `App` and nothing else, and a root-level `App::Service = Other`
// declares no symbol whatsoever, yet both withdraw the identity of
// `App::Service` for every constant-receiver call in the repository.
func scopeEvidenceInvalidationName(fact graph.ScopeImport) string {
	if fact.Kind == graph.ScopeImportRubyConstantIdentityUnknown {
		return fact.LocalName
	}
	return ""
}
