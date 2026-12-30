package project

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/compose-spec/compose-go/v2/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lxc/incus-compose/client"
	"github.com/lxc/incus-compose/watcher"
)

// watchProject loads a compose file next to the given files and returns the
// resources of its services in order, all of them without a selection.
func watchProject(t *testing.T, compose string, files []string, services ...string) (*Project, string, []client.Resource) {
	t.Helper()

	path := writeCompose(t, compose)
	dir := filepath.Dir(path)
	for _, file := range files {
		file = filepath.Join(dir, file)
		require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o755))
		require.NoError(t, os.WriteFile(file, []byte("content\n"), 0o644))
	}
	p, err := New().Load(t.Context(), LoadFiles([]string{path}))
	require.NoError(t, err)
	all, err := p.Resources(t.Context(), client.NewOfflineClient(t.Context(), "test"))
	require.NoError(t, err)

	if len(services) == 0 {
		services = p.ServiceNames()
	}
	var resources []client.Resource
	for _, service := range services {
		resources = append(resources, all[service]...)
	}
	return p, dir, resources
}

func TestWatchesExplicit(t *testing.T) {
	t.Parallel()

	p, dir, resources := watchProject(t, `
services:
  web:
    image: localhost/web
    build: .
    user: "1000"
    environment: {A: b}
    deploy: {replicas: 2}
    volumes:
      - type: bind
        source: ./src/live
        target: /live
        x-incus-compose: {remote: true}
    develop:
      watch:
        - {path: ./src, action: sync+restart, target: /app, include: ["*.go"], ignore: [vendor/], initial_sync: true}
        - {path: ./src, action: sync+exec, target: /app, exec: {command: [reload]}}
        - {path: ./src, action: restart}
        - {path: ./src, action: rebuild}
  db:
    image: docker.io/postgres
`, []string{"Dockerfile", ".dockerignore", "src/live/file"})

	watches, err := p.watches(resources)
	require.NoError(t, err)

	src := filepath.Join(dir, "src")
	instances := []watcher.WatchTag{{Kind: client.KindInstance, Name: "web-1"}, {Kind: client.KindInstance, Name: "web-2"}}
	docker := watcher.Patterns{Root: dir, Patterns: []string{"content"}}
	noise := watcher.Patterns{Root: src, Patterns: watchIgnore}
	live := watcher.Patterns{Root: filepath.Join(src, "live"), Patterns: []string{"."}}
	none := watcher.Patterns{Root: src}

	filtered := watcher.Watch{
		Path:    src,
		Include: []string{"*.go"},
		Exclude: []watcher.Patterns{docker, noise, {Root: src, Patterns: []string{"vendor/"}}, live},
		Tags:    instances,
		Target:  "/app",
	}
	initial, restart := filtered, filtered
	initial.Initial = true
	initial.Exclude = append(slices.Clone(filtered.Exclude), watcher.Patterns{Root: src, Patterns: projectFiles(p.Services["web"].Build)})
	initial.Actions = []watcher.Action{watcher.ActionSync}
	restart.Actions = []watcher.Action{watcher.ActionSync, watcher.ActionRestart}
	assert.Contains(t, initial.Exclude[4].Patterns, "**/compose.yaml")
	assert.Contains(t, initial.Exclude[4].Patterns, "**/Dockerfile")
	assert.Equal(t, []watcher.Watch{
		initial, // An initial sync must not restart anything.
		restart,
		{
			Path:    src,
			Exclude: []watcher.Patterns{docker, noise, none, live},
			Tags:    instances,
			Target:  "/app",
			Actions: []watcher.Action{watcher.ActionSync, watcher.ActionExec},
			Hook:    &client.PostRunHook{Command: []string{"reload"}, User: "1000", Environment: map[string]string{"A": "b"}},
		},
		// Without the live bind: a restart may be wanted for a mounted file.
		{Path: src, Exclude: []watcher.Patterns{docker, noise, none}, Tags: instances, Actions: []watcher.Action{watcher.ActionRestart}},
		{Path: src, Exclude: []watcher.Patterns{docker, noise, none}, Tags: instances, Actions: []watcher.Action{watcher.ActionRebuild}},
	}, watches)
}

func TestWatchesImplicit(t *testing.T) {
	t.Parallel()

	const compose = `
services:
  app:
    image: docker.io/nginx
    configs: [file, inline]
    secrets: [token]
    volumes:
      - {type: bind, source: ./seed.conf, target: /seed.conf, x-incus-compose: {seed: true}}
      - {type: bind, source: ./seed, target: /seed, x-incus-compose: {seed: true}}
    pre_start:
      - command: ["true"]
  other:
    image: docker.io/nginx
    configs: [file]
configs:
  file: {file: ./app.conf}
  inline: {content: text}
secrets:
  token: {file: ./token}
`
	files := []string{"app.conf", "token", "seed.conf", "seed/file"}
	p, dir, resources := watchProject(t, compose, files)
	watches, err := p.watches(resources)
	require.NoError(t, err)

	restart := func(name, file string) watcher.Watch {
		return watcher.Watch{
			Path: filepath.Join(dir, file),
			// Without the pre_start runner, which is not one of the service's instances.
			Tags:    []watcher.WatchTag{{Kind: client.KindInstance, Name: name}},
			Actions: []watcher.Action{watcher.ActionRestart, watcher.ActionRehash},
		}
	}
	require.Len(t, watches, 5)
	assert.Equal(t, filepath.Join(dir, "seed"), watches[0].Path)
	assert.Equal(t, []watcher.Action{watcher.ActionSeed}, watches[0].Actions)
	require.Len(t, watches[0].Tags, 1)
	assert.Equal(t, client.KindStorageVolume, watches[0].Tags[0].Kind)
	assert.Equal(t, []watcher.Watch{
		restart("app-1", "app.conf"),
		restart("app-1", "token"),
		restart("app-1", "seed.conf"),
		restart("other-1", "app.conf"),
	}, watches[1:])

	p, _, resources = watchProject(t, compose, files, "other")
	watches, err = p.watches(resources)
	require.NoError(t, err)
	require.Len(t, watches, 1, "only what is asked for is watched")
}

func TestWatchValidation(t *testing.T) {
	t.Parallel()

	p, _, resources := watchProject(t, "services: {web: {image: docker.io/nginx}}", nil)
	_, err := p.Watch(t.Context(), resources)
	require.ErrorIs(t, err, ErrNothingToWatch)

	for name, test := range map[string]struct {
		trigger types.Trigger
		want    string
	}{
		"rebuild needs a build":     {types.Trigger{Action: types.WatchActionRebuild}, "doesn't have a build section"},
		"sync exec needs a command": {types.Trigger{Action: types.WatchActionSyncExec, Target: "/app"}, "without a command"},
		"sync needs a target":       {types.Trigger{Action: types.WatchActionSync, Target: "app"}, "is not absolute"},
		"unknown action":            {types.Trigger{Action: "invalid"}, "unsupported watch action"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p, dir, resources := watchProject(t, "services: {web: {image: docker.io/nginx}}", nil)
			service := p.Services["web"]
			test.trigger.Path = dir
			service.Develop = &types.DevelopConfig{Watch: []types.Trigger{test.trigger}}
			p.Services["web"] = service
			_, err := p.Watch(t.Context(), resources)
			require.ErrorContains(t, err, test.want)
		})
	}
}

func TestWatch(t *testing.T) {
	t.Parallel()

	p, dir, resources := watchProject(t, `
services:
  web:
    image: docker.io/nginx
    configs: [app]
    develop:
      watch:
        - {path: ., action: sync, target: /app, ignore: [compose.yaml]}
configs:
  app: {file: ./app.conf}
`, []string{"app.conf"})
	batches, err := p.Watch(t.Context(), resources)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "app.conf"), []byte("two\n"), 0o644))

	select {
	case batch := <-batches:
		require.NoError(t, batch.Err)
		file := filepath.Join(dir, "app.conf")
		assert.Equal(t, []watcher.Change{
			{
				Path: file, Kind: client.KindInstance, Name: "web-1",
				Actions: []watcher.Action{watcher.ActionSync},
				Sync:    client.InstanceSyncPath{Source: file, Target: "/app/app.conf"},
			},
			{
				Path: file, Kind: client.KindInstance, Name: "web-1",
				Actions: []watcher.Action{watcher.ActionRestart, watcher.ActionRehash},
			},
		}, batch.Changes)
	case <-time.After(10 * time.Second):
		t.Fatal("no change reported")
	}
}
