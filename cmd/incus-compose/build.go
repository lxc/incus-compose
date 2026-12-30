//go:build !windows

package main

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/urfave/cli/v3"

	"github.com/lxc/incus-compose/client"
)

func newBuildCommand(g *globalFlags) *cli.Command {
	var noCache bool
	var pull string
	var builder string
	var services []string
	var quiet bool
	var check bool
	var printOnly bool
	var buildArg []string
	var withDependencies bool

	return &cli.Command{
		Name:      "build",
		Usage:     "Build or rebuild service images",
		Category:  "compose",
		ArgsUsage: "[SERVICE...]",
		Arguments: []cli.Argument{
			&cli.StringArgs{Name: "service", Max: -1, Destination: &services},
		},
		ShellComplete: completeService(g),
		Flags: []cli.Flag{
			&cli.BoolFlag{
				Name:        "no-cache",
				Usage:       "Do not use a cache when building the image",
				Destination: &noCache,
				Sources:     cli.EnvVars("INCUS_COMPOSE_BUILD_NO_CACHE"),
			},
			&cli.StringFlag{
				Name:        "pull",
				Usage:       `Pull image before running ("always"|"missing"|"never"|"policy")`,
				Value:       "policy",
				Destination: &pull,
				Sources:     cli.EnvVars("INCUS_COMPOSE_BUILD_PULL"),
			},
			&cli.StringFlag{
				Name:        "builder",
				Usage:       "Preferred builder, binary name or absolute path. Empty for auto-detect.",
				Destination: &builder,
				Sources:     cli.EnvVars("INCUS_COMPOSE_BUILD_BUILDER"),
			},
			&cli.BoolFlag{
				Name:        "quiet",
				Aliases:     []string{"q"},
				Usage:       "Suppress the build output",
				Destination: &quiet,
				Sources:     cli.EnvVars("INCUS_COMPOSE_BUILD_QUIET"),
			},
			&cli.StringSliceFlag{
				Name:        "build-arg",
				Usage:       "Set build-time variables (KEY=VALUE, or KEY to take it from the environment). May be specified multiple times.",
				Destination: &buildArg,
				Sources:     cli.EnvVars("INCUS_COMPOSE_BUILD_ARG"),
			},
			&cli.BoolFlag{
				Name:        "with-dependencies",
				Usage:       "Also build the services the given ones depend on",
				Destination: &withDependencies,
				Sources:     cli.EnvVars("INCUS_COMPOSE_BUILD_WITH_DEPENDENCIES"),
			},
			&cli.BoolFlag{
				Name:        "check",
				Usage:       "Accepted for docker compose compatibility, warns and builds nothing",
				Destination: &check,
			},
			&cli.BoolFlag{
				Name:        "print",
				Usage:       "Accepted for docker compose compatibility, warns and builds nothing",
				Destination: &printOnly,
			},
			unsupportedStringFlag("memory", "m"),
			unsupportedStringFlag("provenance"),
			unsupportedBoolFlag("push"),
			unsupportedStringFlag("sbom"),
			unsupportedStringSliceFlag("ssh"),
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			// Neither asks for a build, so ignoring them would do what was not asked.
			for _, f := range []struct {
				name string
				set  bool
			}{{"check", check}, {"print", printOnly}} {
				if f.set {
					_, _ = fmt.Fprintf(cmd.Root().ErrWriter, "Warning: --%s is not supported; nothing was done\n", f.name)
					return nil
				}
			}

			p, c, err := loadProject(ctx, g, client.EnsureProjectWithCreate())
			if err != nil {
				return err
			}

			err = c.Open()
			if err != nil {
				c.LogError("Opening the project client", "error", err)
				return errLogged.Wrap(err)
			}
			defer c.WarnError(c.Done, "Failure during Client.Done()")

			if !g.Debug {
				progress := newProgressRenderer(cmd.Root().ErrWriter, progressMode(ctx), noColor(ctx), "build")
				progress.Start(ctx, c)
				defer progress.Stop(c)
			}

			allResources, err := p.Resources(ctx, c)
			if err != nil {
				c.LogError("Getting project resources in reCreate", "error", err)
				return errLogged.Wrap(err)
			}

			if withDependencies {
				// Grows while it is walked, so dependencies of dependencies are in.
				for i := 0; i < len(services); i++ {
					for dep := range p.Services[services[i]].DependsOn {
						if !slices.Contains(services, dep) {
							services = append(services, dep)
						}
					}
				}
			}

			buildArgs := map[string]string{}
			for _, arg := range buildArg {
				key, value, ok := strings.Cut(arg, "=")
				if !ok {
					value, ok = os.LookupEnv(key)
				}
				if ok {
					buildArgs[key] = value
				}
			}

			stack := client.NewStack(c, client.StackSortDescending(), client.StackWorkers(g.Workers))

			for service, resources := range allResources {
				if len(services) > 0 && !slices.Contains(services, service) {
					continue
				}

				for _, r := range resources {
					if r.Kind() != client.KindImage {
						continue
					}

					img, ok := r.(*client.Image)
					if !ok {
						continue
					}

					if img.Config.Build == nil {
						continue
					}

					if noCache {
						img.Config.Build.NoCache = noCache
					}

					if img.Config.Build.Args == nil {
						img.Config.Build.Args = map[string]string{}
					}
					maps.Copy(img.Config.Build.Args, buildArgs)

					stack.Add(img)
				}
			}

			if len(stack.All()) < 1 {
				if len(services) > 0 {
					err = errors.New("no build-configured services matched the filter")
					c.LogError(err.Error())
					return errLogged.Wrap(err)
				}

				c.LogInfo("No services have a build configuration")
				return nil
			}

			buildInfo := client.BuildInfo{
				Mode:             client.BuildForce,
				PreferredBuilder: builder,
				Quiet:            quiet,
			}

			ensureOpts := []client.Option{
				client.OptionCreate(),
				client.OptionBuild(buildInfo),
			}
			// "missing" and the legacy "policy" are the default, as is anything unknown.
			pullMode := client.PullMissing
			switch pull {
			case "always":
				pullMode = client.PullAlways
			case "never":
				pullMode = client.PullNever
			}

			ensureOpts = append(ensureOpts, client.OptionPullMode(pullMode))

			err = stack.ForAction(client.ActionEnsure).Run(ctx, client.ActionEnsure, ensureOpts...)
			if err != nil {
				c.LogError("Ensuring resources", "error", err)
				return errLogged.Wrap(err)
			}

			return nil
		},
	}
}
