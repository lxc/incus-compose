package watcher

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lxc/incus-compose/client"
)

var anyone = []WatchTag{{Kind: client.KindInstance, Name: "web-1"}}

func write(t *testing.T, path string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte("content"), 0o644))
}

func next(t *testing.T, batches <-chan Batch) Batch {
	t.Helper()
	select {
	case batch, ok := <-batches:
		require.True(t, ok, "the watch ended")
		return batch
	case <-time.After(10 * time.Second):
		t.Fatal("no batch")
		return Batch{}
	}
}

func paths(batch Batch) []string {
	var out []string
	for _, change := range batch.Changes {
		out = append(out, change.Path)
	}
	return out
}

func TestStart(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	hook := &client.PostRunHook{Command: []string{"reload"}}
	copies, rebuilds := []Action{ActionSync, ActionExec}, []Action{ActionRebuild}
	batches, err := Start(t.Context(), []Watch{
		{
			Path:    dir,
			Tags:    []WatchTag{{Kind: client.KindInstance, Name: "web-1"}, {Kind: client.KindInstance, Name: "web-2"}},
			Actions: copies,
			Target:  "/app",
			Hook:    hook,
		},
		{
			Path:    dir,
			Include: []string{"*.mod"},
			Tags:    []WatchTag{{Kind: client.KindInstance, Name: "db-1"}},
			Actions: rebuilds,
		},
	})
	require.NoError(t, err)

	mod, nested := filepath.Join(dir, "go.mod"), filepath.Join(dir, "a", "b", "app.go")
	write(t, mod)
	write(t, nested)
	batch := next(t, batches)
	require.NoError(t, batch.Err)
	assert.Equal(t, []Change{
		{Path: nested, Kind: client.KindInstance, Name: "web-1", Actions: copies, Hook: hook, Sync: client.InstanceSyncPath{Source: nested, Target: "/app/a/b/app.go"}},
		{Path: nested, Kind: client.KindInstance, Name: "web-2", Actions: copies, Hook: hook, Sync: client.InstanceSyncPath{Source: nested, Target: "/app/a/b/app.go"}},
		{Path: mod, Kind: client.KindInstance, Name: "web-1", Actions: copies, Hook: hook, Sync: client.InstanceSyncPath{Source: mod, Target: "/app/go.mod"}},
		{Path: mod, Kind: client.KindInstance, Name: "web-2", Actions: copies, Hook: hook, Sync: client.InstanceSyncPath{Source: mod, Target: "/app/go.mod"}},
		{Path: mod, Kind: client.KindInstance, Name: "db-1", Actions: rebuilds},
	}, batch.Changes)

	require.NoError(t, os.Remove(nested))
	assert.Equal(t, []string{nested, nested}, paths(next(t, batches)), "one for each replica")
}

func TestStartNothing(t *testing.T) {
	t.Parallel()

	_, err := Start(t.Context(), nil)
	require.ErrorContains(t, err, "nothing to watch")
	_, err = Start(t.Context(), []Watch{{Path: t.TempDir(), Include: []string{"["}}})
	require.Error(t, err)
	_, err = Start(t.Context(), []Watch{{Path: string(filepath.Separator)}})
	require.ErrorContains(t, err, "cannot watch the root directory")
}

func TestStartEnds(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	batches, err := Start(ctx, []Watch{{Path: t.TempDir(), Tags: anyone}})
	require.NoError(t, err)
	cancel()
	select {
	case _, ok := <-batches:
		assert.False(t, ok)
	case <-time.After(5 * time.Second):
		t.Fatal("the channel did not close")
	}
}

func TestStartCollectsWhileBusy(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	batches, err := Start(t.Context(), []Watch{{Path: dir, Tags: anyone}})
	require.NoError(t, err)
	first, second := filepath.Join(dir, "first"), filepath.Join(dir, "second")
	write(t, first)
	time.Sleep(2 * quietPeriod)
	write(t, second)
	time.Sleep(2 * quietPeriod)
	assert.Equal(t, []string{first, second}, paths(next(t, batches)))
}

func TestStartInitial(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	kept, changed := filepath.Join(dir, "kept"), filepath.Join(dir, "changed")
	write(t, kept)
	write(t, changed)
	write(t, filepath.Join(dir, "ignored", "file"))
	named := func(name string) []WatchTag { return []WatchTag{{Kind: client.KindInstance, Name: name}} }
	batches, err := Start(t.Context(), []Watch{
		{Path: dir, Initial: true, Tags: named("initial"), Exclude: []Patterns{{Root: dir, Patterns: []string{"ignored/"}}}},
		{Path: dir, Tags: named("changes")},
		{Path: kept, Initial: true, Tags: named("file")},
	})
	require.NoError(t, err)
	write(t, changed)
	assert.Equal(t, []Change{
		{Path: changed, Kind: client.KindInstance, Name: "initial"},
		{Path: changed, Kind: client.KindInstance, Name: "changes"},
		{Path: kept, Kind: client.KindInstance, Name: "initial"},
		{Path: kept, Kind: client.KindInstance, Name: "file"},
	}, next(t, batches).Changes)
}

func TestStartMissingPath(t *testing.T) {
	t.Parallel()

	file := filepath.Join(t.TempDir(), "missing", "nested", "app.go")
	batches, err := Start(t.Context(), []Watch{{Path: file, Tags: anyone}})
	require.NoError(t, err)
	write(t, file)
	assert.Equal(t, []string{file}, paths(next(t, batches)))
}

func TestStartRootRecreated(t *testing.T) {
	t.Parallel()

	root := filepath.Join(t.TempDir(), "dist")
	require.NoError(t, os.Mkdir(root, 0o755))
	batches, err := Start(t.Context(), []Watch{{Path: root, Tags: anyone}})
	require.NoError(t, err)
	require.NoError(t, os.RemoveAll(root))
	assert.Equal(t, []string{root}, paths(next(t, batches)))

	first, second := filepath.Join(root, "first"), filepath.Join(root, "second")
	write(t, first)
	assert.Equal(t, []string{first}, paths(next(t, batches)))
	write(t, second)
	assert.Equal(t, []string{second}, paths(next(t, batches)))
}

func TestStartSymlinkRoot(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("creating symlinks needs privileges on Windows")
	}

	dir := t.TempDir()
	link := filepath.Join(dir, "link")
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "source", "nested"), 0o755))
	require.NoError(t, os.Symlink("source", link))
	batches, err := Start(t.Context(), []Watch{{Path: link, Tags: anyone}})
	require.NoError(t, err)
	file := filepath.Join(link, "nested", "app.go")
	write(t, file)
	assert.Equal(t, []string{file}, paths(next(t, batches)))
}

func TestStartUnreadableDirectory(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs directory permissions that apply to this user")
	}

	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, "ignored"), 0o000))
	batches, err := Start(t.Context(), []Watch{{Path: dir, Tags: anyone, Exclude: []Patterns{{Root: dir, Patterns: []string{"ignored"}}}}})
	require.NoError(t, err)
	file := filepath.Join(dir, "app.go")
	write(t, file)
	batch := next(t, batches)
	require.NoError(t, batch.Err, "an excluded directory is nobody's concern")
	assert.Equal(t, []string{file}, paths(batch))

	require.NoError(t, os.Mkdir(filepath.Join(dir, "secret"), 0o000))
	write(t, file)
	batch = next(t, batches)
	require.ErrorIs(t, batch.Err, os.ErrPermission)
	assert.Equal(t, []string{file}, paths(batch))
}

func TestExcludedDirectoriesAreNotWatched(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	write(t, filepath.Join(dir, "src", "app.go"))
	write(t, filepath.Join(dir, "node_modules", "lib", "index.js"))
	write(t, filepath.Join(dir, "live", "file"))
	watched := func(excludes ...Patterns) []string {
		s, err := newSource(Watch{Path: dir, Exclude: excludes})
		require.NoError(t, err)
		notify, err := fsnotify.NewWatcher()
		require.NoError(t, err)
		defer func() { _ = notify.Close() }()
		_, err = walkRoot(notify, []source{s}, dir)
		require.NoError(t, err)
		return notify.WatchList()
	}

	list := watched(
		Patterns{Root: dir, Patterns: []string{"node_modules/"}},
		Patterns{Root: filepath.Join(dir, "live"), Patterns: []string{"."}},
	)
	assert.ElementsMatch(t, []string{filepath.Dir(dir), dir, filepath.Join(dir, "src")}, list)

	list = watched(Patterns{Root: dir, Patterns: []string{"node_modules", "!node_modules/lib/index.js"}})
	assert.Contains(t, list, filepath.Join(dir, "node_modules", "lib"), "a negated pattern may need the directory")
}

func TestSourceMatches(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	s, err := newSource(Watch{
		Path:    filepath.Join(dir, "src"),
		Include: []string{"**/*.go"},
		Exclude: []Patterns{
			{Root: dir, Patterns: []string{"src/generated*", "!src/generated_keep.go"}},
			{Root: filepath.Join(dir, "src"), Patterns: []string{"vendor/", "**/.git", "**/*~"}},
			{Root: filepath.Join(dir, "src", "live"), Patterns: []string{"."}},
			{Root: filepath.Join(dir, "src"), Patterns: nil},
		},
	})
	require.NoError(t, err)

	for _, test := range []struct {
		path string
		want bool
	}{
		{path: "src/main.go", want: true},
		{path: "src/cmd/app.go", want: true},
		{path: "src/README.md"},
		{path: "src/vendor/app.go"},
		{path: "src/nested/.git/app.go"},
		{path: "src/generated.go"},
		{path: "src/generated_keep.go", want: true},
		{path: "src/live/app.go"},
		{path: "src-other/main.go"},
		{path: "main.go"},
	} {
		t.Run(test.path, func(t *testing.T) {
			matched, err := matchSource(s, filepath.Join(dir, filepath.FromSlash(test.path)))
			require.NoError(t, err)
			assert.Equal(t, test.want, matched)
		})
	}
}

func TestSyncPath(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	file := filepath.Join(root, "sub", "app.go")
	write(t, file)
	gone := filepath.Join(root, "gone")
	for _, test := range []struct {
		name string
		root string
		path string
		want client.InstanceSyncPath
		ok   bool
	}{
		{name: "file below the root", root: root, path: file, want: client.InstanceSyncPath{Source: file, Target: "/app/sub/app.go"}, ok: true},
		{name: "the root is a file", root: file, path: file, want: client.InstanceSyncPath{Source: file, Target: "/app", KeepDir: true}, ok: true},
		{name: "removed", root: root, path: gone, want: client.InstanceSyncPath{Source: gone, Target: "/app/gone"}, ok: true},
		{name: "removed root", root: gone, path: gone, want: client.InstanceSyncPath{Source: gone, Target: "/app", KeepDir: true}, ok: true},
		{name: "directory put back", root: root, path: filepath.Dir(file)},
		{name: "root put back", root: root, path: root},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			got, ok := syncPath(test.root, "/app", test.path)
			assert.Equal(t, test.ok, ok)
			if test.ok {
				assert.Equal(t, test.want, got)
			}
		})
	}
}

func TestSyncPathSymlinkRoot(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("creating symlinks needs privileges on Windows")
	}

	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	file, link := filepath.Join(dir, "file"), filepath.Join(dir, "link")
	require.NoError(t, os.Symlink("file", link))
	_, ok := syncPath(link, "/app", link)
	assert.False(t, ok, "a dangling link must not replace the target")

	write(t, file)
	got, ok := syncPath(link, "/app", link)
	assert.True(t, ok)
	assert.Equal(t, client.InstanceSyncPath{Source: file, Target: "/app", KeepDir: true}, got)

	require.NoError(t, os.Remove(file))
	require.NoError(t, os.Mkdir(file, 0o755))
	_, ok = syncPath(link, "/app", link)
	assert.False(t, ok, "the link must not replace the target")
}
