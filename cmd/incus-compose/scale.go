package main

import (
	"context"
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/urfave/cli/v3"
)

func newScaleCommand() *cli.Command {
	return &cli.Command{
		Name:          "scale",
		Usage:         "Scale services",
		Category:      "compose",
		ArgsUsage:     "SERVICE=REPLICAS...",
		ShellComplete: completeService,
		Flags: []cli.Flag{
			&cli.BoolFlag{
				Name:    "no-deps",
				Usage:   "Don't start linked services",
				Sources: cli.EnvVars("INCUS_COMPOSE_SCALE_NO_DEPS"),
			},
			&cli.DurationFlag{
				Name:    "timeout",
				Usage:   "Timeout for stopping/starting a service",
				Value:   2 * time.Minute,
				Sources: cli.EnvVars("INCUS_COMPOSE_SCALE_TIMEOUT"),
			},
			&cli.DurationFlag{
				Name:    "dependency-timeout",
				Usage:   "Max time to wait for service_healthy depends_on (0 = no limit)",
				Value:   5 * time.Minute,
				Sources: cli.EnvVars("INCUS_COMPOSE_SCALE_DEPENDENCY_TIMEOUT"),
			},
			&cli.BoolFlag{
				Name:    "no-healthd",
				Usage:   "Don't create healthd sidecar for healthchecks",
				Sources: cli.EnvVars("INCUS_COMPOSE_NO_HEALTHD"),
			},
			&cli.BoolFlag{
				Name:    "external-healthd",
				Usage:   "Use healthd but do not try to create or lookup it",
				Sources: cli.EnvVars("INCUS_COMPOSE_EXTERNAL_HEALTHD"),
			},
			&cli.BoolFlag{
				Name:    "no-dns",
				Usage:   "Don't start or configure DNS for the project",
				Sources: cli.EnvVars("INCUS_COMPOSE_NO_DNS", "INCUS_COMPOSE_DISABLE_DNS"),
			},
			&cli.BoolFlag{
				Name:    "allow-local-storage",
				Usage:   `Allow multi-replica deployments on a cluster even when the storage pool is not shared`,
				Sources: cli.EnvVars("INCUS_COMPOSE_ALLOW_LOCAL_STORAGE"),
			},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			if cmd.Args().Len() == 0 {
				return errors.New("scale requires at least one SERVICE=REPLICAS argument")
			}

			scale, err := parseScale(cmd.Args().Slice())
			if err != nil {
				return err
			}

			args, err := newUpArgs(ctx, cmd)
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
