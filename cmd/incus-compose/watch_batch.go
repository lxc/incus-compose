package main

import (
	"maps"
	"slices"
	"strings"

	"github.com/lxc/incus-compose/client"
	"github.com/lxc/incus-compose/watcher"
)

// watchBatch is the work due for a batch of changes. All but the volumes is by
// service: the instances of one are always changed alike.
type watchBatch struct {
	rebuild map[string]bool
	restart map[string]bool
	rehash  map[string]bool
	sync    map[string]map[client.InstanceSyncPath]bool
	exec    []watchExec

	// volumes holds the names of the seed volumes to fill again.
	volumes map[string]bool
}

type watchExec struct {
	service string
	hook    *client.PostRunHook
}

// newWatchBatch groups the changes; services names the service of each instance.
func newWatchBatch(services map[string]string, changes []watcher.Change) watchBatch {
	batch := watchBatch{
		rebuild: map[string]bool{},
		restart: map[string]bool{},
		rehash:  map[string]bool{},
		sync:    map[string]map[client.InstanceSyncPath]bool{},
		volumes: map[string]bool{},
	}

	for _, change := range changes {
		service := services[change.Name]
		for _, action := range change.Actions {
			switch action {
			case watcher.ActionRebuild:
				batch.rebuild[service] = true
			case watcher.ActionRestart:
				batch.restart[service] = true
			case watcher.ActionRehash:
				batch.rehash[service] = true
			case watcher.ActionSync:
				if batch.sync[service] == nil {
					batch.sync[service] = map[client.InstanceSyncPath]bool{}
				}
				batch.sync[service][change.Sync] = true
			case watcher.ActionExec:
				exec := watchExec{service: service, hook: change.Hook}
				if !slices.Contains(batch.exec, exec) {
					batch.exec = append(batch.exec, exec)
				}
			case watcher.ActionSeed:
				batch.volumes[change.Name] = true
			}
		}
	}

	// A rebuild recreates the instances: that restarts them and stamps a fresh hash.
	for service := range batch.rebuild {
		delete(batch.restart, service)
		delete(batch.rehash, service)
	}
	return batch
}

func sortedWatchSyncPaths(set map[client.InstanceSyncPath]bool) []client.InstanceSyncPath {
	paths := make([]client.InstanceSyncPath, 0, len(set))
	for mapping := range set {
		paths = append(paths, mapping)
	}
	slices.SortFunc(paths, func(a, b client.InstanceSyncPath) int {
		if a.Source != b.Source {
			return strings.Compare(a.Source, b.Source)
		}
		return strings.Compare(a.Target, b.Target)
	})
	return paths
}

func watchInstances(resources []client.Resource, service string) []*client.Instance {
	var instances []*client.Instance
	for _, resource := range resources {
		inst, ok := resource.(*client.Instance)
		if ok && inst.ServiceName() == service && !inst.Ignored() {
			instances = append(instances, inst)
		}
	}
	slices.SortFunc(instances, func(a, b *client.Instance) int {
		return strings.Compare(a.IncusName(), b.IncusName())
	})
	return instances
}

func watchSeedVolumes(resources map[string][]client.Resource, names map[string]bool) []*client.StorageVolume {
	volumes := map[string]*client.StorageVolume{}
	for _, res := range resources {
		for _, resource := range res {
			volume, ok := resource.(*client.StorageVolume)
			if ok && names[volume.Name()] {
				volumes[volume.Name()] = volume
			}
		}
	}

	out := make([]*client.StorageVolume, 0, len(volumes))
	for _, name := range slices.Sorted(maps.Keys(volumes)) {
		out = append(out, volumes[name])
	}
	return out
}
