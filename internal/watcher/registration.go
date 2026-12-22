package watcher

import (
	"errors"
	"io/fs"
	pathpkg "path"
	"path/filepath"

	"github.com/fsnotify/fsnotify"

	"github.com/isink17/codegraph/internal/config"
	"github.com/isink17/codegraph/internal/indexer"
)

// addWatchTree registers root and its directories. A missing repository root is
// an error; a descendant disappearing during the walk is harmless because its
// remove event already invalidated that subtree. The artifacts directory is
// registered even though its contents are ignored, because config.json inside
// it changes watcher policy. It reports indexable files when found is non-nil;
// the directory set is owned by the event goroutine.
func addWatchTree(target *fsnotify.Watcher, repoRoot, root string, includes, excludes []string, watchedDirs map[string]struct{}, found func(string)) error {
	addDir := func(path string) error {
		err := error(nil)
		if addWatchHook != nil {
			err = addWatchHook(path)
		}
		if err == nil {
			err = target.Add(path)
		}
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) && path != repoRoot {
				return filepath.SkipDir
			}
			return err
		}
		watchedDirs[path] = struct{}{}
		return nil
	}
	return filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) && path != repoRoot {
			return nil
		}
		if err != nil {
			return err
		}
		logicalRel := ""
		if path != repoRoot {
			var logicalErr error
			logicalRel, logicalErr = watcherEventPath(repoRoot, path)
			if logicalErr != nil {
				return logicalErr
			}
			if d.IsDir() && indexer.ShouldSkipDir(logicalRel, excludes) {
				if pathpkg.Base(logicalRel) == config.RepoArtifactsDir {
					if addErr := addDir(path); addErr != nil && addErr != filepath.SkipDir {
						return addErr
					}
				}
				return filepath.SkipDir
			}
		}
		if d.IsDir() {
			return addDir(path)
		}
		if found != nil && !indexer.ShouldIgnorePath(logicalRel, excludes) && !indexer.ShouldSkipFile(logicalRel, includes, excludes) {
			found(logicalRel)
		}
		return nil
	})
}

// closeFSNotify keeps both output channels draining while the backend closes.
func closeFSNotify(events <-chan fsnotify.Event, errors <-chan error, closeFn func() error) {
	done := make(chan error, 1)
	go func() {
		done <- closeFn()
	}()
	for events != nil || errors != nil {
		select {
		case _, ok := <-events:
			if !ok {
				events = nil
			}
		case _, ok := <-errors:
			if !ok {
				errors = nil
			}
		case err := <-done:
			if err != nil {
				// Close can fail before the backend closes its channels; don't wait forever.
				return
			}
			done = nil
		}
	}
	if done != nil {
		<-done
	}
}

func replaceWatchTree(current *fsnotify.Watcher, makeWatcher func() (*fsnotify.Watcher, error), repoRoot string, includes, excludes []string, watchedDirs map[string]struct{}, closeFirst bool) (*fsnotify.Watcher, error) {
	// closeFirst is used after a lost/closed event stream: the old watcher must
	// be closed before its replacement is created. Config changes keep the old
	// tree alive until the replacement is registered, so a failed replacement
	// does not create an avoidable observation gap.
	if closeFirst {
		closeFSNotify(current.Events, current.Errors, current.Close)
	}
	next, err := makeWatcher()
	if err != nil {
		return nil, err
	}
	clear(watchedDirs)
	if err := addWatchTree(next, repoRoot, repoRoot, includes, excludes, watchedDirs, nil); err != nil {
		closeFSNotify(next.Events, next.Errors, next.Close)
		return nil, err
	}
	if !closeFirst {
		closeFSNotify(current.Events, current.Errors, current.Close)
	}
	return next, nil
}
