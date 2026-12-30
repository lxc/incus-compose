package main

import (
	"context"
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/urfave/cli/v3"
)

func newScaleCommand(g *globalFlags) *cli.Command {
	var f upFlags

	return &cli.Command{
		Name:      "scale",
		Usage:     "Scale services",
		Category:  "compose",
		ArgsUsage: "SERVICE=REPLICAS...",
		Arguments: []cli.Argument{
			&cli.StringArgs{Name: "scale", Max: -1, Destination: &f.Scales},
		},
		ShellComplete: completeService(g),
		Flags: []cli.Flag{
			&cli.BoolFlag{
				Name:        "no-deps",
				Usage:       "Don't start linked services",
				Destination: &f.Args.NoDeps,
				Sources:     cli.EnvVars("INCUS_COMPOSE_SCALE_NO_DEPS"),
			},
			&cli.DurationFlag{
				Name:        "timeout",
				Usage:       "Timeout for stopping/starting a service",
				Value:       2 * time.Minute,
				Destination: &f.Args.Timeout,
				Sources:     cli.EnvVars("INCUS_COMPOSE_SCALE_TIMEOUT"),
			},
			&cli.DurationFlag{
				Name:        "dependency-timeout",
				Usage:       "Max time to wait for service_healthy depends_on (0 = no limit)",
				Value:       5 * time.Minute,
				Destination: &f.Args.DependencyTimeout,
				Sources:     cli.EnvVars("INCUS_COMPOSE_SCALE_DEPENDENCY_TIMEOUT"),
			},
			&cli.BoolFlag{
				Name:        "no-healthd",
				Usage:       "Don't create healthd sidecar for healthchecks",
				Destination: &f.Args.NoHealthd,
				Sources:     cli.EnvVars("INCUS_COMPOSE_NO_HEALTHD"),
			},
			&cli.BoolFlag{
				Name:        "external-healthd",
				Usage:       "Use healthd but do not try to create or lookup it",
				Destination: &f.Args.ExternalHealthd,
				Sources:     cli.EnvVars("INCUS_COMPOSE_EXTERNAL_HEALTHD"),
			},
			&cli.BoolFlag{
				Name:        "no-dns",
				Usage:       "Don't start or configure DNS for the project",
				Destination: &f.Args.NoDNS,
				Sources:     cli.EnvVars("INCUS_COMPOSE_NO_DNS", "INCUS_COMPOSE_DISABLE_DNS"),
			},
			&cli.BoolFlag{
				Name:        "allow-local-storage",
				Usage:       `Allow multi-replica deployments on a cluster even when the storage pool is not shared`,
				Destination: &f.Args.AllowLocalStorage,
				Sources:     cli.EnvVars("INCUS_COMPOSE_ALLOW_LOCAL_STORAGE"),
			},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			if len(f.Scales) == 0 {
				return errors.New("scale requires at least one SERVICE=REPLICAS argument")
			}

			scale, err := parseScale(f.Scales)
			if err != nil {
				return err
			}

			args, err := newUpArgs(ctx, cmd, g, f)
			if err != nil {
				return err
			}
			args.Services = slices.Sorted(maps.Keys(scale))
			args.Scale = scale
			args.Pull = "policy"
			args.Detach = true

			return up(ctx, args)
		},
	}
}
