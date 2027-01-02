package main

import (
	"context"
	"maps"
	"os"
	"os/signal"
	"slices"
	"syscall"
	"time"

	"github.com/urfave/cli/v3"

	"github.com/lxc/incus-compose/client"
	"github.com/lxc/incus-compose/project"
	"github.com/lxc/incus-compose/watcher"
)

func newWatchCommand(g *globalFlags) *cli.Command {
	var args upArgs
	var quiet bool
	var noUp bool
	var scales []string

	return &cli.Command{
		Name:      "watch",
		Usage:     "Watch for file changes and update services",
		Category:  "compose",
		ArgsUsage: "[SERVICE...]",
		Arguments: []cli.Argument{
			&cli.StringArgs{Name: "service", Max: -1, Destination: &args.Services},
		},
		ShellComplete: completeService(g),
		Flags: []cli.Flag{
			&cli.BoolFlag{
				Name:        "no-up",
				Usage:       "Do not build and start services before watching",
				Destination: &noUp,
				Sources:     cli.EnvVars("INCUS_COMPOSE_WATCH_NO_UP"),
			},
			&cli.BoolFlag{
				Name:        "quiet",
				Aliases:     []string{"q"},
				Usage:       "Suppress build output",
				Destination: &quiet,
				Sources:     cli.EnvVars("INCUS_COMPOSE_WATCH_QUIET"),
			},
			&cli.DurationFlag{
				Name:        "timeout",
				Usage:       "Timeout for stopping and starting services",
				Value:       2 * time.Minute,
				Destination: &args.Timeout,
				Sources:     cli.EnvVars("INCUS_COMPOSE_WATCH_TIMEOUT"),
			},
			&cli.DurationFlag{
				Name:        "dependency-timeout",
				Usage:       "Max time to wait for service_healthy and service_completed_successfully depends_on (0 = no limit)",
				Value:       5 * time.Minute,
				Destination: &args.DependencyTimeout,
				Sources:     cli.EnvVars("INCUS_COMPOSE_WATCH_DEPENDENCY_TIMEOUT"),
			},
			&cli.StringSliceFlag{
				Name:        "scale",
				Usage:       "Scale SERVICE to NUM instances (service=num)",
				Destination: &scales,
				Sources:     cli.EnvVars("INCUS_COMPOSE_SCALE"),
			},
			&cli.StringFlag{
				Name:        "pull",
				Usage:       `Pull image before running ("always"|"missing"|"never"|"policy")`,
				Value:       "policy",
				Destination: &args.Pull,
				Sources:     cli.EnvVars("INCUS_COMPOSE_WATCH_PULL"),
			},
			&cli.StringFlag{
				Name:        "builder",
				Usage:       "Preferred builder, binary name or absolute path. Empty for auto-detect.",
				Destination: &args.Builder,
				Sources:     cli.EnvVars("INCUS_COMPOSE_WATCH_BUILDER"),
			},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			scale, err := parseScale(scales)
			if err != nil {
				return err
			}

			// The up that watch runs first is detached, so an interrupt leaves the
			// services running.
			args.Detach = true
			args.Watch = true
			args.BuildDeveloped = true
			args.PullPolicy = true
			args.LoadOptions = buildLoadOptions(ctx, g)
			args.Scale = scale
			args.PullMode = parsePullMode(args.Pull)
			args.Build = client.BuildAuto
			args.QuietPull = quiet
			args.QuietBuild = quiet
			args.Debug = g.Debug
			args.Trace = g.Trace
			args.Workers = g.Workers
			args.Writer = cmd.Root().Writer
			args.ErrWriter = cmd.Root().ErrWriter
			if !noUp {
				return up(ctx, args)
			}

			ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
			defer stop()
			p, c, err := loadProject(ctx, g)
			if err != nil {
				return err
			}
			err = c.Open()
			if err != nil {
				c.LogError("Opening the project client", "error", err)
				return errLogged.Wrap(err)
			}
			defer func() { _ = c.Done() }()

			watch := watchArgsFromUp(args)
			w, err := startWatch(ctx, p, c, watch)
			if err != nil {
				return err
			}
			drifted, err := watchDrifted(ctx, p, c, watch)
			if err != nil {
				return err
			}
			return runWatch(ctx, p, c, w, drifted, watch)
		},
	}
}

func watchArgsFromUp(args upArgs) watchArgs {
	return watchArgs{
		Services:          args.Services,
		NoDeps:            args.NoDeps,
		Scale:             args.Scale,
		Timeout:           args.Timeout,
		DependencyTimeout: args.DependencyTimeout,
		Workers:           args.Workers,
		Debug:             args.Debug,
		Quiet:             args.QuietBuild,
		Builder:           args.Builder,
		Pull:              args.PullMode,
		Writer:            args.ErrWriter,
	}
}

// fileWatch is a running project.Watch.
type fileWatch struct {
	batches <-chan watcher.Batch

	// services names the service of each watched instance.
	services map[string]string
}

// startWatch watches the files of the selected services and their dependencies,
// or of all services without a selection.
func startWatch(ctx context.Context, p *project.Project, c *client.Client, args watchArgs) (fileWatch, error) {
	resources, err := watchResources(ctx, p, c, args.Scale)
	if err != nil {
		return fileWatch{}, err
	}
	selected := filterResources(p, resources, filterResourcesArgs{OnlyServices: args.Services, WithDependencies: !args.NoDeps})

	var watched []client.Resource
	names := map[string]string{}
	for _, service := range slices.Sorted(maps.Keys(selected)) {
		watched = append(watched, selected[service]...)
		for _, inst := range watchInstances(selected[service], service) {
			names[inst.Name()] = service
		}
	}
	batches, err := p.Watch(ctx, watched)
	return fileWatch{batches: batches, services: names}, err
}

// runWatch applies file changes until ctx ends. It never stamps a fresh config
// hash on the drifted services, which would hide the drift from a later up.
func runWatch(ctx context.Context, p *project.Project, c *client.Client, w fileWatch, drifted map[string]bool, args watchArgs) error {
	// Services still to rehash after a failed batch; true when the restart is still due too.
	pending := map[string]bool{}
	for {
		select {
		case <-ctx.Done():
			return nil
		case changed, ok := <-w.batches:
			if !ok {
				return nil
			}
			if changed.Err != nil {
				c.LogWarn("Some file changes may be missed, restart the watcher to be sure", "error", changed.Err)
			}
			batch := newWatchBatch(w.services, changed.Changes)
			for service, restart := range pending {
				// A rebuild applies everything anyway.
				if batch.rebuild[service] {
					continue
				}
				batch.rehash[service] = true
				if restart {
					batch.restart[service] = true
				}
			}
			for service := range drifted {
				if batch.rehash[service] {
					c.LogWarn("Not updating the config hash, the instance differs from the compose file; run up to recreate it", "service", service)
					delete(batch.rehash, service)
				}
			}

			var err error
			pending, err = runWatchBatch(ctx, p, c, batch, args)
			if err != nil {
				if ctx.Err() == nil {
					c.LogError("Applying watch batch", "error", err)
				}
				continue
			}
			for service := range batch.rebuild {
				delete(drifted, service)
			}
		}
	}
}
