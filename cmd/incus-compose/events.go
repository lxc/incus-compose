package main

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strings"

	"github.com/urfave/cli/v3"

	"github.com/lxc/incus-compose/client"
	"github.com/lxc/incus-compose/project"
)

// eventFormats are what incus monitor renders.
var eventFormats = []string{"json", "pretty", "yaml"}

// newEventsCommand implements `incus-compose events` on top of incus monitor.
func newEventsCommand(g *globalFlags) *cli.Command {
	var types []string
	var format string
	var asJSON bool
	var since string
	var until string

	return &cli.Command{
		Name:     "events",
		Usage:    "Receive real time events from the project",
		Category: "compose",
		Flags: []cli.Flag{
			&cli.StringSliceFlag{
				Name:        "type",
				Aliases:     []string{"t"},
				Usage:       "Event type to listen for. May be specified multiple times.",
				Value:       []string{"lifecycle"},
				Destination: &types,
				Sources:     cli.EnvVars("INCUS_COMPOSE_EVENTS_TYPE"),
			},
			&cli.StringFlag{
				Name:        "format",
				Usage:       "Output format: pretty, yaml or json",
				Value:       "pretty",
				Destination: &format,
				Sources:     cli.EnvVars("INCUS_COMPOSE_EVENTS_FORMAT"),
			},
			&cli.BoolFlag{
				Name:        "json",
				Usage:       "Output events as a stream of json objects, short for --format=json",
				Destination: &asJSON,
				Sources:     cli.EnvVars("INCUS_COMPOSE_EVENTS_JSON"),
			},
			&cli.StringFlag{
				Name:        "since",
				Usage:       "Show events since timestamp (accepted but not implemented)",
				Destination: &since,
				Sources:     cli.EnvVars("INCUS_COMPOSE_EVENTS_SINCE"),
			},
			&cli.StringFlag{
				Name:        "until",
				Usage:       "Stream events until timestamp (accepted but not implemented)",
				Destination: &until,
				Sources:     cli.EnvVars("INCUS_COMPOSE_EVENTS_UNTIL"),
			},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			globalClient := client.New(ctx)

			if since != "" {
				_, _ = fmt.Fprintf(cmd.Root().ErrWriter, "Warning: --since is not supported and will be ignored\n")
			}
			if until != "" {
				_, _ = fmt.Fprintf(cmd.Root().ErrWriter, "Warning: --until is not supported and will be ignored\n")
			}

			if cmd.Args().Len() > 0 {
				globalClient.LogError("events reports the whole project; incus monitor cannot filter by service",
					"arguments", cmd.Args().Slice())
				return errLogged.Wrap(fmt.Errorf("events takes no service arguments"))
			}

			if asJSON {
				format = "json"
			}

			if !slices.Contains(eventFormats, format) {
				return fmt.Errorf("unknown format %q, want one of %v", format, eventFormats)
			}

			p, err := project.New().Load(ctx, buildLoadOptions(ctx, g)...)
			if err != nil {
				globalClient.LogError("Loading the project", "error", err)
				return errLogged.Wrap(err)
			}

			iArgs := []string{"monitor", "--format", format}
			for _, t := range types {
				iArgs = append(iArgs, "--type", t)
			}

			if g.DryRun {
				execPath, err := exec.LookPath("incus")
				if err != nil {
					return errors.New("'incus' not found in PATH")
				}

				_, err = fmt.Fprintf(cmd.Root().Writer, "%s %s", execPath, strings.Join(iArgs, " "))
				return err
			}

			return runIncus(ctx, cmd.Root().Writer, cmd.Root().ErrWriter, proxyRemote(g.Remote), []string{"INCUS_PROJECT=" + client.SanitizeProjectName(p.Name)}, iArgs...)
		},
	}
}
