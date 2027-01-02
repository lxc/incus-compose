package main

import (
	"context"
	"slices"

	"github.com/urfave/cli/v3"
)

// newCreateCommand implements `incus-compose create`, an up that starts nothing.
func newCreateCommand(g *globalFlags) *cli.Command {
	var f upFlags

	// These only make sense on an up that starts services and stays.
	omitted := []string{
		"no-start", "detach", "watch", "menu", "attach", "no-attach", "attach-dependencies",
		"no-log-prefix", "timestamps", "wait", "wait-timeout",
		"abort-on-container-exit", "abort-on-container-failure", "exit-code-from",
	}

	return &cli.Command{
		Name:      "create",
		Usage:     "Create containers without starting them",
		Category:  "compose",
		ArgsUsage: "[SERVICE...]",
		Arguments: []cli.Argument{
			&cli.StringArgs{Name: "service", Max: -1, Destination: &f.Args.Services},
		},
		ShellComplete: completeService(g),
		Flags: slices.DeleteFunc(newUpFlags(&f), func(flag cli.Flag) bool {
			return slices.Contains(omitted, flag.Names()[0])
		}),
		Action: func(ctx context.Context, cmd *cli.Command) error {
			scale, err := parseScale(f.Scales)
			if err != nil {
				return err
			}

			args, err := newUpArgs(ctx, cmd, g, f)
			if err != nil {
				return err
			}
			args.Scale = scale
			args.NoStart = true
			args.PullPolicy = true
			return up(ctx, args)
		},
	}
}
