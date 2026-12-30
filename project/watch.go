package project

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"

	"github.com/compose-spec/compose-go/v2/cli"
	"github.com/compose-spec/compose-go/v2/types"
	"github.com/moby/patternmatcher/ignorefile"

	"github.com/lxc/incus-compose/client"
	"github.com/lxc/incus-compose/watcher"
)

// ErrNothingToWatch is returned by Watch when none of the resources has files to watch.
var ErrNothingToWatch = errors.New("none of the selected services is configured for watch")

// Watch reports what changes to the files the resources are made from ask of
// them, until ctx ends.
func (p *Project) Watch(ctx context.Context, resources []client.Resource) (<-chan watcher.Batch, error) {
	watches, err := p.watches(resources)
	if err != nil {
		return nil, err
	}
	if len(watches) == 0 {
		return nil, ErrNothingToWatch
	}
	return watcher.Start(ctx, watches)
}

func (p *Project) watches(resources []client.Resource) ([]watcher.Watch, error) {
	var watches []watcher.Watch
	var services []string
	instances := map[string][]watcher.WatchTag{}
	built := map[string]bool{}
	seen := map[client.Resource]bool{}
	for _, r := range resources {
		if seen[r] {
			continue
		}
		seen[r] = true

		tag := watcher.WatchTag{Kind: r.Kind(), Name: r.Name()}
		switch r := r.(type) {
		case *client.Instance:
			if r.Ignored() {
				continue
			}
			service := r.ServiceName()
			if len(instances[service]) == 0 {
				services = append(services, service)
			}
			instances[service] = append(instances[service], tag)
		case *client.Image:
			if r.Config.Build != nil {
				for _, service := range r.Config.Services {
					built[service] = true
				}
			}
		case *client.StorageVolume:
			if r.Config.HostPath != "" {
				watches = append(watches, watcher.Watch{
					Path:    r.Config.HostPath,
					Tags:    []watcher.WatchTag{tag},
					Actions: []watcher.Action{watcher.ActionSeed},
				})
			}
		}
	}

	for _, name := range services {
		service := p.Services[name]
		liveBinds, files, err := p.watchFiles(service)
		if err != nil {
			return nil, fmt.Errorf("service %s: %w", name, err)
		}

		if service.Develop != nil && len(service.Develop.Watch) > 0 {
			ignore, err := dockerIgnore(service.Build)
			if err != nil {
				return nil, fmt.Errorf("service %s: %w", name, err)
			}
			for _, trigger := range service.Develop.Watch {
				watch := watcher.Watch{
					Path:    trigger.Path,
					Include: trigger.Include,
					Exclude: append(ignore,
						watcher.Patterns{Root: trigger.Path, Patterns: watchIgnore},
						watcher.Patterns{Root: trigger.Path, Patterns: trigger.Ignore},
					),
					Tags: instances[name],
				}

				switch trigger.Action {
				case types.WatchActionRestart:
					watch.Actions = []watcher.Action{watcher.ActionRestart}
				case types.WatchActionRebuild:
					if !built[name] {
						return nil, fmt.Errorf("service %s doesn't have a build section, can't apply %s on watch", name, trigger.Action)
					}
					watch.Actions = []watcher.Action{watcher.ActionRebuild}
				case types.WatchActionSync:
					watch.Actions = []watcher.Action{watcher.ActionSync}
				case types.WatchActionSyncRestart:
					watch.Actions = []watcher.Action{watcher.ActionSync, watcher.ActionRestart}
				case types.WatchActionSyncExec:
					if len(trigger.Exec.Command) == 0 {
						return nil, fmt.Errorf("can't watch with action %q on service %s without a command", trigger.Action, name)
					}
					hook := serviceHook(service, trigger.Exec)
					watch.Hook = &hook
					watch.Actions = []watcher.Action{watcher.ActionSync, watcher.ActionExec}
				default:
					return nil, fmt.Errorf("unsupported watch action %q for service %s", trigger.Action, name)
				}

				if watch.Actions[0] == watcher.ActionSync {
					if !path.IsAbs(trigger.Target) {
						return nil, fmt.Errorf("the watch target %q of service %s is not absolute", trigger.Target, name)
					}
					watch.Target = trigger.Target
					// What is bind-mounted is in the instance already.
					watch.Exclude = append(watch.Exclude, liveBinds...)

					// An initial sync only copies, and not the files that describe the
					// project, so it is a watch of its own.
					if trigger.InitialSync {
						initial := watch
						initial.Initial = true
						initial.Actions = watch.Actions[:1]
						initial.Exclude = append(slices.Clone(watch.Exclude),
							watcher.Patterns{Root: trigger.Path, Patterns: projectFiles(service.Build)})
						watches = append(watches, initial)
					}
				}
				watches = append(watches, watch)
			}
		}

		for _, file := range files {
			watches = append(watches, watcher.Watch{
				Path:    file,
				Tags:    instances[name],
				Actions: []watcher.Action{watcher.ActionRestart, watcher.ActionRehash},
			})
		}
	}

	return watches, nil
}

// watchFiles returns the service's live bind mounts, and the files that are
// pushed on start: configs, secrets and single-file seeds.
func (p *Project) watchFiles(service types.ServiceConfig) ([]watcher.Patterns, []string, error) {
	var binds []watcher.Patterns
	var files []string
	seen := map[string]bool{"": true}
	add := func(file string) {
		if !seen[file] {
			seen[file] = true
			files = append(files, file)
		}
	}

	for _, ref := range service.Configs {
		add(p.Configs[ref.Source].File)
	}
	for _, ref := range service.Secrets {
		add(p.Secrets[ref.Source].File)
	}
	for _, volume := range service.Volumes {
		if inferVolumeType(volume) != types.VolumeTypeBind {
			continue
		}
		options, err := volumeOptionsFor(volume)
		if err != nil {
			return nil, nil, err
		}
		if !options.seed {
			binds = append(binds, watcher.Patterns{Root: volume.Source, Patterns: []string{"."}})
			continue
		}
		info, err := os.Stat(volume.Source)
		if err != nil {
			return nil, nil, err
		}
		if !info.IsDir() {
			add(volume.Source)
		}
	}
	return binds, files, nil
}

// watchIgnore is what docker compose watch ignores too: git and editor files.
var watchIgnore = []string{
	"**/.git",
	"**/*___jb_old___", "**/*___jb_tmp___", "**/.idea/**",
	"**/.#*", "**/#*#",
	"**/4913", "**/*~", "**/.*.swp", "**/.*.swx", "**/.*.swo", "**/.*.swn",
	"**/.*.kate-swp", "**/*-go-tmp-umask",
}

// projectFiles are the compose files and Dockerfiles, wherever they are.
func projectFiles(build *types.BuildConfig) []string {
	names := slices.Concat([]string{"Dockerfile"}, cli.DefaultFileNames, cli.DefaultOverrideFileNames)
	if build != nil && build.Dockerfile != "" {
		names = append(names, filepath.Base(build.Dockerfile))
	}
	patterns := make([]string, len(names))
	for i, name := range names {
		patterns[i] = "**/" + name
	}
	return patterns
}

func dockerIgnore(build *types.BuildConfig) ([]watcher.Patterns, error) {
	if build == nil {
		return nil, nil
	}

	file, err := os.Open(filepath.Join(build.Context, build.Dockerfile+".dockerignore"))
	if os.IsNotExist(err) {
		file, err = os.Open(filepath.Join(build.Context, ".dockerignore"))
	}
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()

	patterns, err := ignorefile.ReadAll(file)
	if err != nil {
		return nil, fmt.Errorf("reading .dockerignore: %w", err)
	}
	// Capped, so appending the rule's own patterns never shares the array.
	return []watcher.Patterns{{Root: build.Context, Patterns: patterns}}[:1:1], nil
}
