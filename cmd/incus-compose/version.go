package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"

	"github.com/urfave/cli/v3"

	"github.com/lxc/incus-compose/cmd/incus-compose/version"
)

func newVersionCommand() *cli.Command {
	var format string
	var short bool

	return &cli.Command{
		Name:  "version",
		Usage: "Print version information",
		Flags: []cli.Flag{
			&cli.StringFlag{
				Name:        "format",
				Aliases:     []string{"f"},
				Usage:       "Format the output. Values: [pretty | json]",
				Value:       "pretty",
				Destination: &format,
			},
			&cli.BoolFlag{
				Name:        "short",
				Usage:       "Shows only the version number",
				Destination: &short,
			},
		},
		Action: func(_ context.Context, cmd *cli.Command) error {
			out := cmd.Writer
			if out == nil && cmd.Root() != nil {
				out = cmd.Root().Writer
			}
			if out == nil {
				out = os.Stdout
			}

			if short {
				_, err := fmt.Fprintf(out, "%s\n", version.Current())
				return err
			}

			if format == "json" {
				data, err := json.Marshal(map[string]string{"version": version.Current()})
				if err != nil {
					return err
				}
				_, err = fmt.Fprintf(out, "%s\n", data)
				return err
			}

			_, err := fmt.Fprintf(out, "incus-compose version %s\n", version.Current())
			return err
		},
	}
}
