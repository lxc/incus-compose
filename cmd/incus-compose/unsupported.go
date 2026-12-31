package main

import (
	"context"
	"fmt"

	"github.com/urfave/cli/v3"
)

// ignoredCommands are the docker compose commands that only warn.
var ignoredCommands = []string{"attach", "bridge", "stats", "wait"}

// refusedCommands are the docker compose commands that fail: a script goes on to use what they produce.
var refusedCommands = []string{"commit", "export", "publish", "push"}

func newIgnoredCommand(name string) *cli.Command {
	return &cli.Command{
		Name:            name,
		Usage:           "Accepted for docker compose compatibility, does nothing",
		Category:        "compose",
		SkipFlagParsing: true,
		Action: func(_ context.Context, cmd *cli.Command) error {
			_, _ = fmt.Fprintf(cmd.Root().ErrWriter, "Warning: %q is not supported; nothing was done\n", cmd.Name)
			return nil
		},
	}
}

func newRefusedCommand(name string) *cli.Command {
	return &cli.Command{
		Name:            name,
		Usage:           "Not supported, returns an error",
		Category:        "compose",
		SkipFlagParsing: true,
		Action: func(_ context.Context, cmd *cli.Command) error {
			return fmt.Errorf("%q is not supported", cmd.Name)
		},
	}
}

func warnUnsupportedFlag(cmd *cli.Command, name string) {
	_, _ = fmt.Fprintf(cmd.Root().ErrWriter, "Warning: --%s is not supported and will be ignored\n", name)
}

func unsupportedBoolFlag(name string) cli.Flag {
	return &cli.BoolFlag{
		Name:  name,
		Usage: "Accepted for docker compose compatibility, not supported",
		Action: func(_ context.Context, cmd *cli.Command, v bool) error {
			if v {
				warnUnsupportedFlag(cmd, name)
			}
			return nil
		},
	}
}

func unsupportedStringFlag(name string, aliases ...string) cli.Flag {
	return &cli.StringFlag{
		Name:    name,
		Aliases: aliases,
		Usage:   "Accepted for docker compose compatibility, not supported",
		Action: func(_ context.Context, cmd *cli.Command, _ string) error {
			warnUnsupportedFlag(cmd, name)
			return nil
		},
	}
}

func unsupportedStringSliceFlag(name string, aliases ...string) cli.Flag {
	return &cli.StringSliceFlag{
		Name:    name,
		Aliases: aliases,
		Usage:   "Accepted for docker compose compatibility, not supported",
		Action: func(_ context.Context, cmd *cli.Command, _ []string) error {
			warnUnsupportedFlag(cmd, name)
			return nil
		},
	}
}

// ignoredBoolFlag accepts a flag that asks for what already happens.
func ignoredBoolFlag(name, usage string, aliases ...string) cli.Flag {
	return &cli.BoolFlag{Name: name, Aliases: aliases, Usage: usage}
}
