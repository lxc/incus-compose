// Package watcher reports file changes, tagged with the resources they affect.
package watcher

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	pathpkg "path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/fsnotify/fsnotify"

	"github.com/lxc/incus-compose/client"
)

// quietPeriod is how long the files must stay unchanged before a batch is reported.
const quietPeriod = 500 * time.Millisecond

// Action is one thing a change asks for.
type Action string

const (
	// ActionSync copies the path to its target in the instance, or deletes it there.
	ActionSync Action = "sync"
	// ActionRestart restarts the instance.
	ActionRestart Action = "restart"
	// ActionRehash updates the instance's config hash, once a restart applied the file.
	ActionRehash Action = "rehash"
	// ActionExec runs the hook in the instance.
	ActionExec Action = "exec"
	// ActionRebuild builds the instance's image and recreates the instance.
	ActionRebuild Action = "rebuild"
	// ActionSeed fills the storage volume from its host directory again.
	ActionSeed Action = "seed"
)

// WatchTag names a resource a watch is related to.
type WatchTag struct {
	Kind client.Kind
	Name string
}

// Patterns are .dockerignore patterns relative to Root; "." matches all of Root.
type Patterns struct {
	Root     string
	Patterns []string
}

// Watch is a file or directory to watch, which does not have to exist yet.
type Watch struct {
	Path string

	// Include limits the watch to paths matching these patterns, relative to Path.
	Include []string
	Exclude []Patterns

	// Initial reports the files that exist at the start as changed, once.
	Initial bool

	// Tags are the resources a change is reported for, Actions what it asks of each.
	Tags    []WatchTag
	Actions []Action

	// Target is where Path is in the instance, for ActionSync.
	Target string

	// Hook is the command to run, for ActionExec.
	Hook *client.PostRunHook
}

// Change is what one changed path asks of one resource.
type Change struct {
	Path string

	Kind    client.Kind
	Name    string
	Actions []Action

	// Sync is what to copy where, for ActionSync.
	Sync client.InstanceSyncPath

	// Hook is the command to run, for ActionExec.
	Hook *client.PostRunHook
}

// Batch is what changed until the files were quiet.
type Batch struct {
	Changes []Change

	// Err is set when some changes may be missing from this and later batches.
	Err error
}

// Start watches until ctx ends, then closes the channel. While nobody takes a
// batch it keeps growing, so a slow reader loses nothing.
func Start(ctx context.Context, watches []Watch) (<-chan Batch, error) {
	if len(watches) == 0 {
		return nil, errors.New("nothing to watch")
	}

	sources := make([]source, 0, len(watches))
	for _, w := range watches {
		s, err := newSource(w)
		if err != nil {
			return nil, fmt.Errorf("watching %s: %w", w.Path, err)
		}
		sources = append(sources, s)
	}

	notify, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, fmt.Errorf("creating file watcher: %w", err)
	}

	open := map[match]bool{}
	var missed error
	for _, s := range sources {
		t, err := walkRoot(notify, sources, s.path)
		if err != nil {
			_ = notify.Close()
			return nil, fmt.Errorf("watching %s: %w", s.path, err)
		}
		found, err := matchFiles(sources, t.files)
		missed = errors.Join(missed, t.skipped, err)
		for _, m := range found {
			if watches[m.watch].Initial {
				open[m] = true
			}
		}
	}

	out := make(chan Batch)
	go run(ctx, runArgs{notify: notify, watches: watches, sources: sources, open: open, missed: missed, out: out})

	return out, nil
}

// runArgs is what the goroutine is given, and all of it is the goroutine's from
// then on.
type runArgs struct {
	notify  *fsnotify.Watcher
	watches []Watch
	sources []source

	// open holds the matches of the batch being collected.
	open   map[match]bool
	missed error

	out chan<- Batch
}

// run collects changes and hands them over once the files are quiet.
func run(ctx context.Context, a runArgs) {
	defer close(a.out)
	defer func() { _ = a.notify.Close() }()

	timer := time.NewTimer(quietPeriod)
	defer timer.Stop()

	// ready is nil, and so never selected, until the batch is complete.
	var ready chan<- Batch
	var batch Batch

	for {
		select {
		case <-ctx.Done():
			return

		case <-timer.C:
			batch = Batch{Changes: newChanges(a.open, a.sources, a.watches), Err: a.missed}
			if len(batch.Changes) > 0 || batch.Err != nil {
				ready = a.out
			}

		case ready <- batch:
			ready, a.missed = nil, nil
			clear(a.open)

		case err := <-a.notify.Errors:
			if errors.Is(err, fsnotify.ErrEventOverflow) {
				err = fmt.Errorf("too many changes at once, some were missed: %w", err)
			}
			a.missed = errors.Join(a.missed, err)

			ready = nil
			timer.Reset(quietPeriod)

		case event := <-a.notify.Events:
			t, walkErr := walkEvent(a.notify, a.sources, event)
			found, err := matchFiles(a.sources, t.files)
			err = errors.Join(t.skipped, walkErr, err)
			if len(found) == 0 && err == nil {
				continue
			}

			for _, m := range found {
				a.open[m] = true
			}
			a.missed = errors.Join(a.missed, err)

			ready = nil
			timer.Reset(quietPeriod)
		}
	}
}

// newChanges lists what the open matches ask for, in a stable order.
func newChanges(open map[match]bool, sources []source, watches []Watch) []Change {
	matches := slices.SortedFunc(maps.Keys(open), func(a, b match) int {
		return cmp.Or(strings.Compare(a.path, b.path), cmp.Compare(a.watch, b.watch))
	})

	var changes []Change
	for _, m := range matches {
		w := watches[m.watch]
		sync, ok := syncPath(sources[m.watch].path, w.Target, m.path)
		if !ok {
			continue
		}
		for _, tag := range w.Tags {
			change := Change{Path: m.path, Kind: tag.Kind, Name: tag.Name, Actions: w.Actions, Hook: w.Hook}
			if w.Target != "" {
				change.Sync = sync
			}
			changes = append(changes, change)
		}
	}
	return changes
}

// syncPath answers where path goes. It is false for a directory that was put
// back since it was removed: its files have changes of their own, and copying it
// whole would bypass the filters.
func syncPath(root, target, path string) (client.InstanceSyncPath, bool) {
	rel, _ := within(root, path)
	sync := client.InstanceSyncPath{Source: path, Target: pathpkg.Join(target, filepath.ToSlash(rel))}

	info, err := os.Lstat(path)
	if rel == "." {
		sync.KeepDir = true
		if err == nil && info.Mode()&fs.ModeSymlink != 0 {
			// A linked root stands for what it points to. One that points nowhere
			// has nothing to copy, and must not replace the target.
			sync.Source, err = filepath.EvalSymlinks(path)
			if err != nil {
				return sync, false
			}
			info, err = os.Stat(path)
		}
	}
	return sync, err != nil || !info.IsDir()
}
