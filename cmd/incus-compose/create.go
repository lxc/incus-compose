package main

import (
	"context"
	"slices"

	"github.com/urfave/cli/v3"
)

// newCreateCommand implements `incus-compose create`, an up that starts nothing.
func newCreateCommand() *cli.Command {
	// These only make sense on an up that starts services and stays.
	omitted := []string{
		"no-start", "detach", "watch", "menu", "attach", "no-attach", "attach-dependencies",
		"no-log-prefix", "timestamps", "wait", "wait-timeout",
		"abort-on-container-exit", "abort-on-container-failure", "exit-code-from",
	}

	return &cli.Command{
		Name:          "create",
		Usage:         "Create containers without starting them",
		Category:      "compose",
		ArgsUsage:     "[SERVICE...]",
		ShellComplete: completeService,
		Flags: slices.DeleteFunc(newUpCommand().Flags, func(f cli.Flag) bool {
			return slices.Contains(omitted, f.Names()[0])
		}),
		Action: func(ctx context.Context, cmd *cli.Command) error {
			scale, err := parseScale(cmd.StringSlice("scale"))
			if err != nil {
				return err
			}

			args, err := newUpArgs(ctx, cmd)
			if err != nil {
				return err
			}
			args.Scale = scale
			args.NoStart = true
			return up(ctx, args)
		},
	}
}
