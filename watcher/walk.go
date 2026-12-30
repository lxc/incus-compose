package watcher

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/fsnotify/fsnotify"
)

// tree is what a walk found.
type tree struct {
	files []string

	// skipped says which directories could not be read, and so are not watched.
	skipped error
}

// walkRoot watches a source's path, or what exists of the way there.
func walkRoot(notify *fsnotify.Watcher, sources []source, root string) (tree, error) {
	existing := root
	for {
		_, err := os.Stat(existing)
		if err == nil {
			break
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return tree{}, err
		}
		existing = filepath.Dir(existing)
	}
	parent := filepath.Dir(existing)
	if parent == existing {
		return tree{}, errors.New("cannot watch the root directory")
	}

	// The parent reports a file's changes, and a directory being recreated:
	// a directory's own watch dies with it.
	err := notify.Add(parent)
	if err != nil && !errors.Is(err, fs.ErrPermission) {
		return tree{}, err
	}
	return walk(notify, sources, existing)
}

// walkEvent answers the files an event is about, and watches new directories.
func walkEvent(notify *fsnotify.Watcher, sources []source, event fsnotify.Event) (tree, error) {
	if event.Name == "" {
		return tree{}, nil
	}
	if event.Has(fsnotify.Create) {
		return walk(notify, sources, event.Name)
	}

	stat := os.Lstat
	if isRoot(sources, event.Name) {
		stat = os.Stat
	}
	info, err := stat(event.Name)
	// The files in a directory have events of their own.
	if err == nil && info.IsDir() {
		return tree{}, nil
	}
	return tree{files: []string{event.Name}}, nil
}

// walk watches the directories below root that a source needs, and lists the
// files in them.
func walk(notify *fsnotify.Watcher, sources []source, root string) (tree, error) {
	var t tree
	skip := func(err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return filepath.SkipDir
		}
		if errors.Is(err, fs.ErrPermission) {
			t.skipped = errors.Join(t.skipped, fmt.Errorf("skipping an unreadable directory: %w", err))
			return filepath.SkipDir
		}
		return err
	}

	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return skip(err)
		}
		path = filepath.Clean(path)

		if entry.Type()&fs.ModeSymlink != 0 && isRoot(sources, path) {
			info, err := os.Stat(path)
			if err == nil && info.IsDir() {
				// The trailing separator makes WalkDir follow the link.
				linked, err := walk(notify, sources, path+string(filepath.Separator))
				t.files = append(t.files, linked.files...)
				t.skipped = errors.Join(t.skipped, linked.skipped)
				return err
			}
		}

		if !entry.IsDir() {
			t.files = append(t.files, path)
			return nil
		}

		needed, err := needsDir(sources, path)
		if err != nil {
			return err
		}
		if !needed {
			return filepath.SkipDir
		}
		err = notify.Add(path)
		if err != nil {
			return skip(fmt.Errorf("%s: %w", path, err))
		}
		return nil
	})
	return t, err
}
