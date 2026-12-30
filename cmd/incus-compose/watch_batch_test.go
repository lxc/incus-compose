package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lxc/incus-compose/client"
	"github.com/lxc/incus-compose/watcher"
)

func TestNewWatchBatch(t *testing.T) {
	t.Parallel()

	hook := &client.PostRunHook{Command: []string{"reload"}}
	a := client.InstanceSyncPath{Source: "/src/a", Target: "/app/a"}
	b := client.InstanceSyncPath{Source: "/src/b", Target: "/app/b"}
	copies := []watcher.Action{watcher.ActionSync, watcher.ActionExec}
	pushed := []watcher.Action{watcher.ActionRestart, watcher.ActionRehash}
	instance := func(name string, actions []watcher.Action) watcher.Change {
		return watcher.Change{Kind: client.KindInstance, Name: name, Actions: actions}
	}

	batch := newWatchBatch(map[string]string{"web-1": "web", "web-2": "web", "api-1": "api", "build-1": "build"}, []watcher.Change{
		{Kind: client.KindInstance, Name: "web-1", Actions: copies, Sync: a, Hook: hook},
		{Kind: client.KindInstance, Name: "web-2", Actions: copies, Sync: a, Hook: hook},
		{Kind: client.KindInstance, Name: "web-1", Actions: copies, Sync: b, Hook: hook},
		instance("api-1", pushed),
		instance("build-1", pushed),
		instance("build-1", []watcher.Action{watcher.ActionRebuild}),
		{Kind: client.KindStorageVolume, Name: "seed", Actions: []watcher.Action{watcher.ActionSeed}},
	})
	assert.Equal(t, watchBatch{
		rebuild: map[string]bool{"build": true},
		restart: map[string]bool{"api": true},
		rehash:  map[string]bool{"api": true},
		sync:    map[string]map[client.InstanceSyncPath]bool{"web": {a: true, b: true}},
		exec:    []watchExec{{service: "web", hook: hook}},
		volumes: map[string]bool{"seed": true},
	}, batch)
}

func TestWatchInstances(t *testing.T) {
	t.Parallel()

	c := client.NewOfflineClient(t.Context(), "test")
	newInstance := func(name, service string, ignored bool) client.Resource {
		resource, err := c.Resource(client.KindInstance, name, &client.InstanceConfig{ServiceName: service, IgnoreStack: ignored})
		require.NoError(t, err)
		return resource
	}
	resources := []client.Resource{
		newInstance("web-2", "web", false),
		newInstance("runner", "web", true),
		newInstance("db-1", "db", false),
		newInstance("web-1", "web", false),
	}

	instances := watchInstances(resources, "web")
	require.Len(t, instances, 2)
	assert.Equal(t, "web-1", instances[0].IncusName())
	assert.Equal(t, "web-2", instances[1].IncusName())
}

func TestWatchSeedVolumes(t *testing.T) {
	t.Parallel()

	c := client.NewOfflineClient(t.Context(), "test")
	newVolume := func(name string) *client.StorageVolume {
		resource, err := c.Resource(client.KindStorageVolume, name, &client.StorageVolumeConfig{})
		require.NoError(t, err)
		return resource.(*client.StorageVolume)
	}
	a, z, other := newVolume("a"), newVolume("z"), newVolume("other")
	resources := map[string][]client.Resource{"web": {z, other, a}, "db": {z}}
	assert.Equal(t, []*client.StorageVolume{a, z}, watchSeedVolumes(resources, map[string]bool{"a": true, "z": true}))
}
