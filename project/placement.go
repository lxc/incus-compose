package project

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/compose-spec/compose-go/v2/types"
	incusApi "github.com/lxc/incus/v7/shared/api"

	"github.com/lxc/incus-compose/client"
)

// serviceAllowLocalStorage reports whether service sets x-incus-compose.allow-local-storage: true.
func serviceAllowLocalStorage(service types.ServiceConfig) bool {
	var raw map[string]any
	ok, err := service.Extensions.Get("x-incus-compose", &raw)
	if !ok || err != nil {
		return false
	}

	allow, _ := raw["allow-local-storage"].(bool)

	return allow
}

// serviceRestartPolicy returns the effective restart policy for a service,
// falling back to deploy.restart_policy.condition when service.Restart is empty.
func serviceRestartPolicy(service types.ServiceConfig) string {
	if service.Restart != "" {
		return service.Restart
	}

	if service.Deploy == nil || service.Deploy.RestartPolicy == nil {
		return ""
	}

	switch service.Deploy.RestartPolicy.Condition {
	case "none":
		return "no"
	case "on-failure":
		return "on-failure"
	case "any", "":
		return "always"
	default:
		return service.Deploy.RestartPolicy.Condition
	}
}

// stackPlacement holds the cluster-wide state shared across services in one Resources call.
type stackPlacement struct {
	clustered            bool
	serverName           string
	networkType          string
	stackSingleNode      bool
	existingVolumeTarget string
	members              []incusApi.ClusterMember
	serviceRemote        map[string]bool
}

// resolveStackPlacement gathers cluster membership, storage locality, and any
// existing local-volume target once for the whole stack.
func (p *Project) resolveStackPlacement(ctx context.Context, c *client.Client) (*stackPlacement, error) {
	sp := &stackPlacement{}
	if c == nil || !c.Global().IsClustered() {
		return sp, nil
	}

	members, err := c.Global().ClusterMembers()
	if err != nil {
		return nil, fmt.Errorf("listing cluster members: %w", err)
	}

	sp.clustered = true
	sp.serverName = c.Global().ServerName()
	sp.networkType = c.NetworkType()
	sp.members = members
	sp.serviceRemote = make(map[string]bool, len(p.Services))

	for _, service := range p.Services {
		remotePool, err := p.isServiceStorageRemote(c, service)
		if err != nil {
			return nil, fmt.Errorf("service %q: checking storage pool: %w", service.Name, err)
		}

		sp.serviceRemote[service.Name] = remotePool
	}

	sp.stackSingleNode = stackNeedsSingleNode(sp.networkType, p.ClientConfig.Network.Driver, p.Networks, sp.serviceRemote)

	if sp.stackSingleNode {
		target, err := p.resolveStackVolumeTarget(ctx, c)
		if err != nil {
			return nil, err
		}

		sp.existingVolumeTarget = target
	}

	return sp, nil
}

// clusterPlacementEnv holds the cluster state needed to resolve placement for a service.
type clusterPlacementEnv struct {
	clustered            bool
	serverName           string
	networkType          string
	remotePool           bool
	stackSingleNode      bool
	existingVolumeTarget string
	members              []incusApi.ClusterMember
}

// resolveServicePlacement computes the desired replica count and per-replica
// cluster target member names for a service.
func (p *Project) resolveServicePlacement(c *client.Client, sp *stackPlacement, service types.ServiceConfig, scaleOverride *int) (int, []string, error) {
	var env clusterPlacementEnv
	if sp != nil && sp.clustered {
		env = clusterPlacementEnv{
			clustered:            true,
			serverName:           sp.serverName,
			networkType:          sp.networkType,
			remotePool:           sp.serviceRemote[service.Name],
			stackSingleNode:      sp.stackSingleNode,
			existingVolumeTarget: sp.existingVolumeTarget,
			members:              sp.members,
		}
	}

	desired, targets, warnLocal, err := resolveServicePlacementEnv(env, service, scaleOverride, p.ClientConfig.AllowLocalStorage)
	if err != nil {
		return 0, nil, err
	}

	if warnLocal && c != nil {
		c.LogWarn(
			"Deploying multiple replicas on a cluster with local storage; volumes and instances are member-local",
			"service", service.Name,
			"replicas", desired,
		)
	}

	return desired, targets, nil
}

func resolveServicePlacementEnv(env clusterPlacementEnv, service types.ServiceConfig, scaleOverride *int, projectAllowLocal bool) (int, []string, bool, error) {
	mode := "replicated"
	if service.Deploy != nil && service.Deploy.Mode != "" {
		mode = service.Deploy.Mode
	}

	switch mode {
	case "replicated", "global":
	default:
		return 0, nil, false, fmt.Errorf("service %q: unsupported deploy.mode %q (must be replicated or global)", service.Name, mode)
	}

	desired := 1
	if scaleOverride != nil {
		desired = *scaleOverride
	} else if service.Deploy != nil && service.Deploy.Replicas != nil {
		desired = *service.Deploy.Replicas
	}

	if !env.clustered {
		if mode == "global" && scaleOverride == nil {
			desired = 1
		}

		return desired, make([]string, desired), false, nil
	}

	var constraints []string
	var preferences []types.PlacementPreferences
	var maxReplicas uint64
	if service.Deploy != nil {
		constraints = service.Deploy.Placement.Constraints
		preferences = service.Deploy.Placement.Preferences
		maxReplicas = service.Deploy.Placement.MaxReplicas
	}

	candidates, err := filterClusterMembers(env.members, constraints)
	if err != nil {
		return 0, nil, false, fmt.Errorf("service %q: %w", service.Name, err)
	}

	if len(candidates) == 0 {
		return 0, nil, false, fmt.Errorf("service %q: no online cluster members satisfy placement constraints", service.Name)
	}

	if mode == "global" && scaleOverride == nil {
		desired = len(candidates)
	}

	if desired == 0 {
		return 0, nil, false, nil
	}

	if maxReplicas > 0 && uint64(desired) > uint64(len(candidates))*maxReplicas {
		return 0, nil, false, fmt.Errorf(
			"service %q: desired replicas (%d) exceed max_replicas_per_node (%d) across %d matching cluster member(s)",
			service.Name, desired, maxReplicas, len(candidates),
		)
	}

	scales := desired > 1 || mode == "global"
	allowLocal := projectAllowLocal || serviceAllowLocalStorage(service)
	warnLocal := false

	if scales && !env.remotePool {
		if !allowLocal {
			return 0, nil, false, fmt.Errorf(
				"service %q: cannot deploy multiple replicas on a cluster without shared (remote) storage; use a remote storage pool or set x-incus-compose.allow-local-storage: true (--allow-local-storage)",
				service.Name,
			)
		}

		warnLocal = true
	}

	hasPlacement := mode == "global" || len(constraints) > 0 || len(preferences) > 0 || maxReplicas > 0

	// Single replica with no explicit placement co-locates on a single node when
	// the stack uses a bridge network or any local storage pool (#213, #310).
	if desired == 1 && !hasPlacement {
		if env.stackSingleNode {
			if env.existingVolumeTarget != "" {
				return 1, []string{env.existingVolumeTarget}, warnLocal, nil
			}

			return 1, []string{env.serverName}, warnLocal, nil
		}

		return 1, []string{""}, warnLocal, nil
	}

	if mode == "global" && scaleOverride == nil {
		targets := make([]string, len(candidates))
		for i, m := range candidates {
			targets[i] = m.ServerName
		}

		return desired, targets, warnLocal, nil
	}

	ordered := orderClusterMembers(candidates, preferences, env.serverName)
	targets := make([]string, desired)
	for i := range desired {
		targets[i] = ordered[i%len(ordered)].ServerName
	}

	return desired, targets, warnLocal, nil
}

// isServiceStorageRemote reports whether all storage pools used by the service
// are remote (shared) cluster storage pools.
func (p *Project) isServiceStorageRemote(c *client.Client, service types.ServiceConfig) (bool, error) {
	defaultRemote, err := c.Global().IsStoragePoolRemote(c.Config().DefaultStoragePool)
	if err != nil {
		return false, err
	}
	if !defaultRemote {
		return false, nil
	}

	for _, cVol := range service.Volumes {
		if inferVolumeType(cVol) != "volume" {
			continue
		}

		volDef := p.Volumes[cVol.Source]
		pool := volumeXIncusComposePool(volDef)
		if pool == "" {
			continue
		}

		remote, err := c.Global().IsStoragePoolRemote(pool)
		if err != nil {
			return false, err
		}
		if !remote {
			return false, nil
		}
	}

	return true, nil
}

// stackNeedsSingleNode reports whether the stack must be co-located on a single
// cluster member because it uses a bridge network or any local storage pool.
func stackNeedsSingleNode(networkType string, projectDriver string, networks types.Networks, serviceRemote map[string]bool) bool {
	if networkType == "bridge" || projectDriver == "bridge" {
		return true
	}

	for _, net := range networks {
		if net.Driver == "bridge" {
			return true
		}
	}

	for _, remote := range serviceRemote {
		if !remote {
			return true
		}
	}

	return false
}

// inferVolumeType fills in the short-syntax volume type from the source path.
func inferVolumeType(cVol types.ServiceVolumeConfig) string {
	if cVol.Type != "" || cVol.Source == "" {
		return cVol.Type
	}

	if strings.HasPrefix(cVol.Source, "/") || strings.HasPrefix(cVol.Source, ".") {
		return "bind"
	}

	return "volume"
}

// volumeOverrideName strips compose-go's synthetic <project>_<key> default so
// only explicit `name:` or external names are treated as overrides.
func volumeOverrideName(projectName string, key string, volDef types.VolumeConfig) string {
	if !volDef.External && volDef.Name == projectName+"_"+key {
		return ""
	}

	return volDef.Name
}

// resolveStackVolumeTarget finds the single cluster member holding any existing
// local-pool volumes belonging to services in the project.
func (p *Project) resolveStackVolumeTarget(ctx context.Context, c *client.Client) (string, error) {
	conn, err := c.Connection()
	if err != nil {
		if errors.Is(err, client.ErrDisconnected) {
			return "", nil
		}

		return "", err
	}

	defaultPool := c.Config().DefaultStoragePool
	localPools := map[string]struct{}{}

	checkPool := func(pool string) error {
		if pool == "" {
			return nil
		}
		_, seen := localPools[pool]
		if seen {
			return nil
		}
		remote, err := c.Global().IsStoragePoolRemote(pool)
		if err != nil {
			return err
		}
		if !remote {
			localPools[pool] = struct{}{}
		}
		return nil
	}

	err = checkPool(defaultPool)
	if err != nil {
		return "", err
	}

	for _, volDef := range p.Volumes {
		err = checkPool(volumeXIncusComposePool(volDef))
		if err != nil {
			return "", err
		}
	}

	if len(localPools) == 0 {
		return "", nil
	}

	volumesByPool := make(map[string][]incusApi.StorageVolume, len(localPools))
	for pool := range localPools {
		vols, err := conn.GetStoragePoolVolumes(ctx, c.IncusProject(), pool, "custom", nil)
		if err != nil {
			return "", fmt.Errorf("listing volumes in pool %q: %w", pool, err)
		}
		volumesByPool[pool] = vols
	}

	return existingStackVolumeTarget(p.Name, p.Services, p.Volumes, defaultPool, volumesByPool)
}

func existingStackVolumeTarget(projectName string, services types.Services, volumes types.Volumes, defaultPool string, volumesByPool map[string][]incusApi.StorageVolume) (string, error) {
	wantedByPool := map[string]map[string]struct{}{}
	addWanted := func(pool string, incusName string) {
		if pool == "" || incusName == "" {
			return
		}
		names, ok := wantedByPool[pool]
		if !ok {
			names = map[string]struct{}{}
			wantedByPool[pool] = names
		}
		names[incusName] = struct{}{}
	}

	serviceNames := make(map[string]struct{}, len(services))

	for _, service := range services {
		serviceNames[service.Name] = struct{}{}

		for _, cVol := range service.Volumes {
			switch inferVolumeType(cVol) {
			case "volume":
				volDef := volumes[cVol.Source]
				pool := volumeXIncusComposePool(volDef)
				if pool == "" {
					pool = defaultPool
				}

				overrideName := volumeOverrideName(projectName, cVol.Source, volDef)
				addWanted(pool, client.StorageVolumeIncusName(cVol.Source, bool(volDef.External), overrideName))
			case "bind":
				if cVol.Source != "" {
					addWanted(defaultPool, client.StorageVolumeIncusName("bind-"+cVol.Source, false, ""))
				}
			}
		}
	}

	var locations []string
	for pool, vols := range volumesByPool {
		wanted := wantedByPool[pool]
		for _, v := range vols {
			if v.Location == "" || v.Location == "none" {
				continue
			}

			_, matched := wanted[v.Name]
			if !matched && pool == defaultPool {
				svc := v.Config[client.PrefetchVolumeServiceKey]
				if svc != "" {
					_, matched = serviceNames[svc]
				}
			}

			if !matched {
				continue
			}

			if !slices.Contains(locations, v.Location) {
				locations = append(locations, v.Location)
			}
		}
	}

	if len(locations) == 0 {
		return "", nil
	}

	if len(locations) > 1 {
		slices.Sort(locations)
		return "", fmt.Errorf("local volumes exist on multiple cluster members (%s); remove unwanted copies or run down --volumes", strings.Join(locations, ", "))
	}

	return locations[0], nil
}

// filterClusterMembers filters online cluster members against Compose placement constraints.
func filterClusterMembers(members []incusApi.ClusterMember, constraints []string) ([]incusApi.ClusterMember, error) {
	parsed := make([]placementConstraint, 0, len(constraints))
	for _, raw := range constraints {
		pc, err := parsePlacementConstraint(raw)
		if err != nil {
			return nil, err
		}
		parsed = append(parsed, pc)
	}

	var out []incusApi.ClusterMember
	for _, m := range members {
		if m.Status != "" && !strings.EqualFold(m.Status, "Online") {
			continue
		}

		matched := true
		for _, pc := range parsed {
			if !pc.matches(m) {
				matched = false
				break
			}
		}

		if matched {
			out = append(out, m)
		}
	}

	return out, nil
}

type placementConstraint struct {
	key   string
	op    string
	value string
}

func parsePlacementConstraint(raw string) (placementConstraint, error) {
	for _, op := range []string{"==", "!="} {
		lhs, rhs, ok := strings.Cut(raw, op)
		if !ok {
			continue
		}

		lhs = strings.TrimSpace(lhs)
		rhs = strings.TrimSpace(rhs)
		if lhs == "" {
			break
		}

		switch {
		case lhs == "node.hostname",
			lhs == "node.id",
			lhs == "node.role",
			lhs == "node.group",
			lhs == "node.failure_domain",
			lhs == "node.architecture",
			lhs == "node.description",
			strings.HasPrefix(lhs, "node.labels."):
			return placementConstraint{key: lhs, op: op, value: rhs}, nil
		default:
			return placementConstraint{}, fmt.Errorf("unsupported placement constraint key %q in %q", lhs, raw)
		}
	}

	return placementConstraint{}, fmt.Errorf("invalid placement constraint %q (expected '<key> == <value>' or '<key> != <value>')", raw)
}

func (c placementConstraint) matches(m incusApi.ClusterMember) bool {
	var match bool

	switch {
	case c.key == "node.hostname" || c.key == "node.id":
		match = m.ServerName == c.value
	case c.key == "node.role":
		match = slices.Contains(m.Roles, c.value)
	case c.key == "node.group":
		match = slices.Contains(m.Groups, c.value)
	case c.key == "node.failure_domain":
		match = m.FailureDomain == c.value
	case c.key == "node.architecture":
		match = m.Architecture == c.value
	case c.key == "node.description":
		match = m.Description == c.value
	case strings.HasPrefix(c.key, "node.labels."):
		labelKey := strings.TrimPrefix(c.key, "node.labels.")
		match = m.Config["user.label."+labelKey] == c.value
	}

	if c.op == "!=" {
		return !match
	}

	return match
}

// orderClusterMembers orders candidate cluster members to spread replicas evenly
// across the buckets named by preferences (or by server name, starting with
// the connected server when no spread preference is given).
func orderClusterMembers(candidates []incusApi.ClusterMember, preferences []types.PlacementPreferences, preferredServer string) []incusApi.ClusterMember {
	sorted := slices.Clone(candidates)
	slices.SortFunc(sorted, func(a, b incusApi.ClusterMember) int {
		if a.ServerName == preferredServer && b.ServerName != preferredServer {
			return -1
		}
		if b.ServerName == preferredServer && a.ServerName != preferredServer {
			return 1
		}
		return strings.Compare(a.ServerName, b.ServerName)
	})

	if len(preferences) == 0 || len(sorted) <= 1 {
		return sorted
	}

	spreadKey := strings.TrimSpace(preferences[0].Spread)
	rest := preferences[1:]
	if spreadKey == "" {
		return orderClusterMembers(sorted, rest, preferredServer)
	}

	var bucketOrder []string
	buckets := map[string][]incusApi.ClusterMember{}
	for _, m := range sorted {
		val := memberSpreadValue(m, spreadKey)
		_, exists := buckets[val]
		if !exists {
			bucketOrder = append(bucketOrder, val)
		}
		buckets[val] = append(buckets[val], m)
	}

	if len(rest) > 0 {
		for _, bKey := range bucketOrder {
			buckets[bKey] = orderClusterMembers(buckets[bKey], rest, preferredServer)
		}
	}

	var out []incusApi.ClusterMember
	for len(out) < len(sorted) {
		for _, bKey := range bucketOrder {
			if len(buckets[bKey]) > 0 {
				out = append(out, buckets[bKey][0])
				buckets[bKey] = buckets[bKey][1:]
			}
		}
	}

	return out
}

func memberSpreadValue(m incusApi.ClusterMember, spreadKey string) string {
	switch {
	case spreadKey == "node.failure_domain":
		return m.FailureDomain
	case spreadKey == "node.hostname" || spreadKey == "node.id":
		return m.ServerName
	case spreadKey == "node.group":
		if len(m.Groups) > 0 {
			return m.Groups[0]
		}
		return ""
	case strings.HasPrefix(spreadKey, "node.labels."):
		labelKey := strings.TrimPrefix(spreadKey, "node.labels.")
		return m.Config["user.label."+labelKey]
	default:
		return m.ServerName
	}
}
