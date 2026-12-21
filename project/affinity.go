package project

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/compose-spec/compose-go/v2/types"
	"github.com/dominikbraun/graph"
	incusApi "github.com/lxc/incus/v7/shared/api"

	"github.com/lxc/incus-compose/client"
)

// xicPlacement is the x-incus-compose.placement block of a service.
type xicPlacement struct {
	Affinity     []xicAffinityRule `mapstructure:"affinity"`
	AntiAffinity []xicAffinityRule `mapstructure:"anti-affinity"`
}

type xicAffinityRule struct {
	Service string `mapstructure:"service"`
	Soft    bool   `mapstructure:"soft"`
}

// serviceAffinity extracts x-incus-compose.placement. Unlike
// allow-local-storage a malformed value fails: ignoring it would quietly place
// the services wrong.
func serviceAffinity(service types.ServiceConfig) (xicPlacement, error) {
	var ext struct {
		Placement xicPlacement `mapstructure:"placement"`
	}

	_, err := service.Extensions.Get("x-incus-compose", &ext)
	if err != nil {
		return xicPlacement{}, fmt.Errorf("service %q: parsing x-incus-compose.placement: %w", service.Name, err)
	}

	return ext.Placement, nil
}

// runsEverywhere reports whether a service has a replica on every online member.
func runsEverywhere(service types.ServiceConfig) bool {
	return service.Deploy != nil && service.Deploy.Mode == "global" && len(service.Deploy.Placement.Constraints) == 0
}

// validateAffinity rejects affinity rules that no cluster could satisfy.
func validateAffinity(services types.Services, disabled types.Services) error {
	var errs error

	rules := make(map[string]xicPlacement, len(services))
	for _, name := range slices.Sorted(maps.Keys(services)) {
		placement, err := serviceAffinity(services[name])
		if err != nil {
			errs = errors.Join(errs, err)
			continue
		}

		rules[name] = placement

		check := func(kind string, peer string) {
			_, enabled := services[peer]
			_, known := disabled[peer]

			if peer == name {
				errs = errors.Join(errs, fmt.Errorf("service %q: %s references the service itself", name, kind))
			} else if !enabled && !known {
				errs = errors.Join(errs, fmt.Errorf("service %q: %s references unknown service %q", name, kind, peer))
			}
		}

		for _, rule := range placement.Affinity {
			check("affinity", rule.Service)
		}

		for _, rule := range placement.AntiAffinity {
			check("anti-affinity", rule.Service)

			if !rule.Soft && runsEverywhere(services[rule.Service]) {
				errs = errors.Join(errs, fmt.Errorf(
					"service %q: anti-affinity to global service %q is impossible (%s runs on all nodes)",
					name, rule.Service, rule.Service,
				))
			}
		}
	}

	if errs != nil {
		return errs
	}

	_, err := affinityOrder(rules)

	return err
}

// affinityOrder returns the services named in rules, each one after those its
// affinity names. An anti-affinity orders too, but not when that closes a
// cycle: two services avoiding each other is no contradiction.
func affinityOrder(rules map[string]xicPlacement) ([]string, error) {
	g := graph.New(graph.StringHash, graph.Directed(), graph.PreventCycles())

	for name, placement := range rules {
		_ = g.AddVertex(name)

		for _, rule := range slices.Concat(placement.Affinity, placement.AntiAffinity) {
			_ = g.AddVertex(rule.Service)
		}
	}

	names := slices.Sorted(maps.Keys(rules))

	// Backward, so that the edge closing a cycle, where the error starts naming
	// it, belongs to its first service.
	for _, name := range slices.Backward(names) {
		for _, rule := range rules[name].Affinity {
			err := g.AddEdge(rule.Service, name)
			if errors.Is(err, graph.ErrEdgeCreatesCycle) {
				path, err := graph.ShortestPath(g, name, rule.Service)
				if err != nil {
					return nil, fmt.Errorf("circular affinity detected at service %q: %w", name, err)
				}

				slices.Reverse(path)

				return nil, fmt.Errorf("circular affinity detected: %s -> %s", name, strings.Join(path, " -> "))
			}

			if err != nil && !errors.Is(err, graph.ErrEdgeAlreadyExists) {
				return nil, fmt.Errorf("adding affinity edge %s -> %s: %w", name, rule.Service, err)
			}
		}
	}

	for _, name := range names {
		for _, rule := range rules[name].AntiAffinity {
			err := g.AddEdge(rule.Service, name)
			if err != nil && !errors.Is(err, graph.ErrEdgeAlreadyExists) && !errors.Is(err, graph.ErrEdgeCreatesCycle) {
				return nil, fmt.Errorf("adding anti-affinity edge %s -> %s: %w", name, rule.Service, err)
			}
		}
	}

	order, err := graph.TopologicalSort(g)
	if err != nil {
		return nil, fmt.Errorf("ordering services by affinity: %w", err)
	}

	return order, nil
}

// placeByAffinity replaces in placements the targets of every service named in
// rules, which must only name services that have replicas.
func placeByAffinity(sp *stackPlacement, services types.Services, scale map[string]int, rules map[string]xicPlacement, placements map[string]servicePlacement) error {
	order, err := affinityOrder(rules)
	if err != nil {
		return err
	}

	followed := map[string]struct{}{}

	// Whichever of two services is placed later has to avoid the other, so
	// anti-affinity is recorded on both.
	avoid := map[string][]xicAffinityRule{}
	for _, name := range slices.Sorted(maps.Keys(rules)) {
		for _, rule := range rules[name].Affinity {
			followed[rule.Service] = struct{}{}
		}

		for _, rule := range rules[name].AntiAffinity {
			followed[rule.Service] = struct{}{}
			avoid[name] = append(avoid[name], rule)
			avoid[rule.Service] = append(avoid[rule.Service], xicAffinityRule{Service: name, Soft: rule.Soft})
		}
	}

	placed := map[string][]string{}
	runs := func(service string, m incusApi.ClusterMember) bool {
		return slices.Contains(placed[service], m.ServerName)
	}

	for _, name := range order {
		service := services[name]
		desired := placements[name].desired

		var constraints []string
		var preferences []types.PlacementPreferences
		var maxReplicas int
		var global bool
		if service.Deploy != nil {
			constraints = service.Deploy.Placement.Constraints
			preferences = service.Deploy.Placement.Preferences
			maxReplicas = int(service.Deploy.Placement.MaxReplicas)

			_, scaled := scale[name]
			global = service.Deploy.Mode == "global" && !scaled
		}

		candidates, err := filterClusterMembers(sp.members, constraints)
		if err != nil {
			return fmt.Errorf("service %q: %w", name, err)
		}

		var hard []string
		for _, rule := range rules[name].Affinity {
			if !rule.Soft {
				hard = append(hard, "affinity to "+rule.Service)
				candidates = slices.DeleteFunc(candidates, func(m incusApi.ClusterMember) bool { return !runs(rule.Service, m) })
			}
		}

		for _, rule := range avoid[name] {
			if !rule.Soft && len(placed[rule.Service]) > 0 {
				hard = append(hard, "anti-affinity to "+rule.Service)
				candidates = slices.DeleteFunc(candidates, func(m incusApi.ClusterMember) bool { return runs(rule.Service, m) })
			}
		}

		if len(candidates) == 0 {
			return fmt.Errorf("service %q: no online cluster member satisfies its placement (%s)", name, strings.Join(slices.Concat(constraints, hard), ", "))
		}

		if global {
			desired = len(candidates)
			maxReplicas = 1
		}

		if maxReplicas > 0 && desired > len(candidates)*maxReplicas {
			return fmt.Errorf(
				"service %q: desired replicas (%d) exceed max_replicas_per_node (%d) across %d cluster member(s) left by %s",
				name, desired, maxReplicas, len(candidates), strings.Join(hard, ", "),
			)
		}

		ordered := orderClusterMembers(candidates, preferences, sp.serverName)
		slices.SortStableFunc(ordered, func(a, b incusApi.ClusterMember) int {
			for _, rule := range rules[name].Affinity {
				if runs(rule.Service, a) != runs(rule.Service, b) {
					if runs(rule.Service, a) {
						return -1
					}

					return 1
				}
			}

			for _, rule := range avoid[name] {
				if runs(rule.Service, a) != runs(rule.Service, b) {
					if runs(rule.Service, b) {
						return -1
					}

					return 1
				}
			}

			return 0
		})

		targets := make([]string, desired)
		used := map[string]int{}

		// A target only counts when an instance is created, so the others have to
		// follow a service to where it already runs, not to where it would go.
		_, ok := followed[name]
		if ok {
			for i := range targets {
				location := sp.locations[client.SanitizeIncusName(instanceName(service, i+1, desired), -1)]
				allowed := slices.ContainsFunc(ordered, func(m incusApi.ClusterMember) bool { return m.ServerName == location })
				if allowed && (maxReplicas == 0 || used[location] < maxReplicas) {
					targets[i] = location
					used[location]++
				}
			}
		}

		for i := range targets {
			if targets[i] == "" {
				// The first of the least used, which is round-robin.
				targets[i] = slices.MinFunc(ordered, func(a, b incusApi.ClusterMember) int {
					return used[a.ServerName] - used[b.ServerName]
				}).ServerName
				used[targets[i]]++
			}
		}

		placed[name] = targets
		placements[name] = servicePlacement{desired: desired, targets: targets}
	}

	return nil
}
