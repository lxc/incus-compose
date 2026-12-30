package main

import (
	"context"
	"os"
	"slices"
	"strings"

	"github.com/urfave/cli/v3"

	"github.com/lxc/incus-compose/client"
)

// volumeEntry is one listed volume: the compose name, its Incus name and what
// the server reports for it.
type volumeEntry struct {
	Name        string   `json:"name"`
	IncusName   string   `json:"incus_name"`
	Pool        string   `json:"pool"`
	ContentType string   `json:"content_type,omitempty"`
	UsedBy      []string `json:"used_by,omitempty"`
	Description string   `json:"description,omitempty"`
	External    bool     `json:"external,omitempty"`
	Services    []string `json:"services"`
}

// newVolumesCommand implements `incus-compose volumes`, listing the named
// volumes the project's services use that the server already holds.
func newVolumesCommand(g *globalFlags) *cli.Command {
	var format string
	var quiet bool
	var services []string

	return &cli.Command{
		Name:      "volumes",
		Usage:     "List volumes",
		Category:  "compose",
		ArgsUsage: "[SERVICE...]",
		Arguments: []cli.Argument{
			&cli.StringArgs{Name: "service", Max: -1, Destination: &services},
		},
		ShellComplete: completeService(g),
		Flags: []cli.Flag{
			&cli.StringFlag{
				Name:        "format",
				Usage:       "Format the output. Values: [table | compact | json]",
				Value:       "table",
				Destination: &format,
				Action: func(ctx context.Context, cmd *cli.Command, v string) error {
					return validateListFormat(v, "table", "compact", "json")
				},
				Sources: cli.EnvVars("INCUS_COMPOSE_VOLUMES_FORMAT"),
			},
			&cli.BoolFlag{
				Name:        "quiet",
				Aliases:     []string{"q"},
				Usage:       "Only display volume names",
				Destination: &quiet,
				Sources:     cli.EnvVars("INCUS_COMPOSE_VOLUMES_QUIET"),
			},
		},
		Before: readOnly,
		Action: func(ctx context.Context, cmd *cli.Command) error {
			p, c, err := loadProject(ctx, g)
			if err != nil {
				return err
			}
			defer func() { _ = c.Done() }()

			err = checkServices(p, c, services)
			if err != nil {
				return err
			}

			resources, err := p.Resources(ctx, c)
			if err != nil {
				c.LogError("Getting project resources", "error", err)
				return errLogged.Wrap(err)
			}

			grouped := groupResources(p, resources, []client.Kind{client.KindStorageVolume}, services)

			conn, err := c.Connection()
			if err != nil {
				return err
			}

			entries := []volumeEntry{}
			for _, g := range grouped {
				vol, ok := g.resource.(*client.StorageVolume)
				if !ok {
					continue
				}

				// Bind-seed volumes back host mounts; they are an implementation
				// detail, not compose volumes.
				if vol.Config.HostPath != "" {
					continue
				}

				pool := vol.Config.Pool
				if pool == "" {
					pool = c.Config().DefaultStoragePool
				}

				// Read-only lookup: a volume the project does not hold yet is
				// skipped, as docker compose volumes lists created volumes only.
				full, _, err := conn.GetStoragePoolVolume(ctx, c.IncusProject(), pool, "custom", vol.IncusName(), nil)
				if err != nil {
					continue
				}

				entries = append(entries, volumeEntry{
					Name:        vol.Name(),
					IncusName:   vol.IncusName(),
					Pool:        pool,
					ContentType: full.ContentType,
					UsedBy:      usedByNames(full.UsedBy),
					Description: full.Description,
					External:    vol.Config.External,
					Services:    g.services,
				})
			}

			slices.SortFunc(entries, func(a, b volumeEntry) int {
				return strings.Compare(a.IncusName, b.IncusName)
			})

			w := cmd.Root().Writer
			if w == nil {
				w = os.Stdout
			}

			header := []string{"NAME", "INCUS NAME", "POOL", "USED BY", "SERVICES"}
			rows := make([][]string, 0, len(entries))
			names := make([]string, 0, len(entries))
			for _, e := range entries {
				rows = append(rows, []string{
					e.Name,
					e.IncusName,
					e.Pool,
					strings.Join(e.UsedBy, ", "),
					strings.Join(e.Services, ", "),
				})
				names = append(names, e.IncusName)
			}

			return writeList(w, format, quiet, noColor(ctx), header, rows, names, entries)
		},
	}
}

// usedByNames extracts the instance names from a volume's used-by URLs.
func usedByNames(usedBy []string) []string {
	names := make([]string, 0, len(usedBy))
	for _, u := range usedBy {
		name := u
		i := strings.LastIndex(name, "/instances/")
		if i >= 0 {
			name = name[i+len("/instances/"):]
		}
		name, _, _ = strings.Cut(name, "?")
		names = append(names, name)
	}
	return names
}
