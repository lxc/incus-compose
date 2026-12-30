package main

import (
	"context"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/urfave/cli/v3"

	"github.com/lxc/incus-compose/client"
)

// imageEntry is one listed image: the compose reference, its project alias
// and what the server reports for it.
type imageEntry struct {
	Image        string   `json:"image"`
	IncusName    string   `json:"incus_name"`
	Fingerprint  string   `json:"fingerprint"`
	Size         int64    `json:"size"`
	Architecture string   `json:"architecture,omitempty"`
	Created      string   `json:"created,omitempty"`
	Services     []string `json:"services"`
}

// newImagesCommand implements `incus-compose images`, listing the images the
// project's services use that the server already holds.
func newImagesCommand(g *globalFlags) *cli.Command {
	var format string
	var quiet bool
	var services []string

	return &cli.Command{
		Name:      "images",
		Usage:     "List images used by the services",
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
				Sources: cli.EnvVars("INCUS_COMPOSE_IMAGES_FORMAT"),
			},
			&cli.BoolFlag{
				Name:        "quiet",
				Aliases:     []string{"q"},
				Usage:       "Only display image fingerprints",
				Destination: &quiet,
				Sources:     cli.EnvVars("INCUS_COMPOSE_IMAGES_QUIET"),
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

			grouped := groupResources(p, resources, []client.Kind{client.KindImage}, services)

			conn, err := c.Connection()
			if err != nil {
				return err
			}

			entries := []imageEntry{}
			for alias, g := range grouped {
				img, ok := g.resource.(*client.Image)
				if !ok {
					continue
				}

				// Read-only lookups: an image the project does not hold yet is
				// skipped, as docker compose images lists created containers only.
				a, _, err := conn.GetImageAlias(ctx, c.IncusProject(), alias, nil)
				if err != nil {
					continue
				}

				entry := imageEntry{
					Image:       img.Name(),
					IncusName:   alias,
					Fingerprint: a.Target,
					Services:    g.services,
				}

				info, _, err := conn.GetImage(ctx, c.IncusProject(), a.Target, nil)
				if err == nil {
					entry.Size = info.Size
					entry.Architecture = info.Architecture
					if !info.CreatedAt.IsZero() {
						entry.Created = info.CreatedAt.Format(time.RFC3339)
					}
				}

				entries = append(entries, entry)
			}

			slices.SortFunc(entries, func(a, b imageEntry) int {
				return strings.Compare(a.IncusName, b.IncusName)
			})

			w := cmd.Root().Writer
			if w == nil {
				w = os.Stdout
			}

			header := []string{"IMAGE", "INCUS NAME", "FINGERPRINT", "SIZE", "SERVICES"}
			rows := make([][]string, 0, len(entries))
			names := make([]string, 0, len(entries))
			for _, e := range entries {
				rows = append(rows, []string{
					e.Image,
					e.IncusName,
					shortFingerprint(e.Fingerprint),
					formatSize(e.Size),
					strings.Join(e.Services, ", "),
				})
				names = append(names, e.Fingerprint)
			}

			return writeList(w, format, quiet, noColor(ctx), header, rows, names, entries)
		},
	}
}

// shortFingerprint truncates a fingerprint to the short ID docker shows.
func shortFingerprint(fingerprint string) string {
	if len(fingerprint) > 12 {
		return fingerprint[:12]
	}
	return fingerprint
}

// formatSize renders a byte count human-readable; 0 means unknown.
func formatSize(n int64) string {
	if n <= 0 {
		return ""
	}

	units := []string{"B", "kB", "MB", "GB", "TB"}
	f := float64(n)
	i := 0
	for f >= 1000 && i < len(units)-1 {
		f /= 1000
		i++
	}

	s := strconv.FormatFloat(f, 'f', 1, 64)
	s = strings.TrimSuffix(s, ".0")
	return s + units[i]
}
