package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/lxc/incus-compose/client"
	"github.com/lxc/incus-compose/project"
)

// groupedResource is one Incus-side resource with the services using it.
type groupedResource struct {
	resource client.Resource
	services []string
}

// groupResources filters the project's resources to the given kinds and
// services (all when empty) and groups them by Incus name, recording the
// services using each. Services are visited in name order so the kept
// resource is deterministic when several spellings share one Incus name.
func groupResources(p *project.Project, resources map[string][]client.Resource, kinds []client.Kind, services []string) map[string]*groupedResource {
	args := filterResourcesArgs{OnlyServices: services, IncludeKinds: kinds}
	filtered := filterResources(p, resources, args)

	grouped := map[string]*groupedResource{}
	for _, service := range slices.Sorted(maps.Keys(filtered)) {
		for _, r := range filtered[service] {
			g, ok := grouped[r.IncusName()]
			if !ok {
				g = &groupedResource{resource: r}
				grouped[r.IncusName()] = g
			}
			g.services = append(g.services, service)
		}
	}
	for _, g := range grouped {
		slices.Sort(g.services)
	}
	return grouped
}

// checkServices returns an error when a named service is not in the project.
func checkServices(p *project.Project, c *client.Client, services []string) error {
	for _, s := range services {
		_, ok := p.Services[s]
		if !ok {
			err := client.ErrNotFound.WithKindName(client.KindInstance, s)
			c.LogError("Service not found", "service", s)
			return errLogged.Wrap(err)
		}
	}
	return nil
}

// writeList renders a listing command's output: quiet names one per line, a
// JSON array for format json, or the table via renderTable otherwise.
func writeList(w io.Writer, format string, quiet, noColor bool, header []string, rows [][]string, names []string, value any) error {
	if quiet {
		for _, name := range names {
			_, _ = fmt.Fprintln(w, name)
		}
		return nil
	}

	switch strings.SplitN(format, ",", 2)[0] {
	case "table", "compact":
		return renderTable(w, format, header, rows, noColor)
	case "json":
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(value)
	default:
		return errLogged.Wrap(errors.New("invalid format"))
	}
}
