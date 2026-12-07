package indexer

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/isink17/codegraph/internal/parser"
	"github.com/isink17/codegraph/internal/platform"
)

// produceFileTasks owns filesystem admission. It deliberately returns missing
// path evidence separately: those paths are watcher deletions, not walk errors.
func produceFileTasks(
	ctx context.Context,
	root string,
	candidatePaths []string,
	pathScoped bool,
	include, exclude []string,
	registry *parser.Registry,
	swiftModules swiftModuleMap,
	manifestChanged bool,
	tasks chan<- fileTask,
) ([]string, error) {
	missing := make([]string, 0, min(len(candidatePaths), 128))
	send := func(task fileTask) error {
		select {
		case tasks <- task:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	makeTask := func(path, rel, adapterRel string, info fs.FileInfo) fileTask {
		adapter := registry.AdapterFor(adapterRel)
		language := ""
		if adapter != nil {
			language = adapter.Language()
		}
		return fileTask{
			path: path, rel: rel, info: info, adapter: adapter, language: language,
			swiftModule: swiftModules.moduleFor(rel), swiftPackage: swiftModules.packageFor(rel),
			swiftProject: manifestChanged,
		}
	}
	if pathScoped {
		for _, rel := range candidatePaths {
			if shouldIgnorePath(rel, exclude) || shouldSkipFile(rel, include, exclude) {
				continue
			}
			abs := filepath.Join(root, rel)
			info, err := candidateFileInfo(abs)
			if err != nil && !os.IsNotExist(err) {
				return missing, err
			}
			if info == nil {
				missing = append(missing, rel)
				continue
			}
			if err := send(makeTask(abs, rel, rel, info)); err != nil {
				return missing, err
			}
		}
		return missing, nil
	}
	err := walkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if path == root {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		nativeRel := filepath.Clean(rel)
		logicalRel, err := platform.NativeRelativeToLogical(nativeRel)
		if err != nil {
			return err
		}
		if d.IsDir() && shouldSkipDir(logicalRel, exclude) {
			return filepath.SkipDir
		}
		if d.IsDir() || shouldSkipFile(logicalRel, include, exclude) {
			return nil
		}
		info, err := entryFileInfo(path, d)
		if err != nil || info == nil {
			return err
		}
		return send(makeTask(path, logicalRel, nativeRel, info))
	})
	return missing, err
}
