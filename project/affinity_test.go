package project

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/compose-spec/compose-go/v2/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lxc/incus-compose/client"
)

func TestLoadAffinity(t *testing.T) {
	t.Parallel()

	load := func(t *testing.T, services string) error {
		t.Helper()

		dir := t.TempDir()
		err := os.WriteFile(filepath.Join(dir, "compose.yaml"), []byte("name: shop\nservices:\n"+services), 0o600)
		require.NoError(t, err)

		_, err = New().Load(t.Context(), LoadWorkingDir(dir))

		return err
	}

	tests := []struct {
		name     string
		services string
		wantErr  string
	}{
		{
			name: "affinity and anti-affinity",
			services: `
  db: {image: a}
  cache: {image: a}
  app:
    image: a
    x-incus-compose:
      placement:
        affinity: [{service: db}]
        anti-affinity: [{service: cache, soft: true}]
`,
		},
		{
			name: "circular affinity",
			services: `
  a: {image: a, x-incus-compose: {placement: {affinity: [{service: b}]}}}
  b: {image: a, x-incus-compose: {placement: {affinity: [{service: a}]}}}
`,
			wantErr: "circular affinity detected: a -> b -> a",
		},
		{
			name: "circular affinity over three services",
			services: `
  a: {image: a, x-incus-compose: {placement: {affinity: [{service: c}]}}}
  b: {image: a, x-incus-compose: {placement: {affinity: [{service: a}]}}}
  c: {image: a, x-incus-compose: {placement: {affinity: [{service: b}]}}}
`,
			wantErr: "circular affinity detected: a -> c -> b -> a",
		},
		{
			name: "mutual anti-affinity is no cycle",
			services: `
  a: {image: a, x-incus-compose: {placement: {anti-affinity: [{service: b}]}}}
  b: {image: a, x-incus-compose: {placement: {anti-affinity: [{service: a}]}}}
`,
		},
		{
			name:     "unknown service",
			services: `  app: {image: a, x-incus-compose: {placement: {affinity: [{service: nonexistent}]}}}`,
			wantErr:  `service "app": affinity references unknown service "nonexistent"`,
		},
		{
			name:     "itself",
			services: `  app: {image: a, x-incus-compose: {placement: {anti-affinity: [{service: app}]}}}`,
			wantErr:  `service "app": anti-affinity references the service itself`,
		},
		{
			name: "service of an inactive profile",
			services: `
  db: {image: a, profiles: [full]}
  app: {image: a, x-incus-compose: {placement: {affinity: [{service: db, soft: true}]}}}
`,
		},
		{
			name: "not a list of rules",
			services: `
  db: {image: a}
  app: {image: a, x-incus-compose: {placement: {affinity: [db]}}}
`,
			wantErr: `service "app": parsing x-incus-compose.placement`,
		},
		{
			name: "hard anti-affinity to a global service",
			services: `
  agent: {image: a, deploy: {mode: global}}
  app: {image: a, x-incus-compose: {placement: {anti-affinity: [{service: agent}]}}}
`,
			wantErr: `service "app": anti-affinity to global service "agent" is impossible (agent runs on all nodes)`,
		},
		{
			name: "soft anti-affinity to a global service",
			services: `
  agent: {image: a, deploy: {mode: global}}
  app: {image: a, x-incus-compose: {placement: {anti-affinity: [{service: agent, soft: true}]}}}
`,
		},
		{
			name: "hard anti-affinity to a constrained global service",
			services: `
  agent: {image: a, deploy: {mode: global, placement: {constraints: [node.role == database]}}}
  app: {image: a, x-incus-compose: {placement: {anti-affinity: [{service: agent}]}}}
`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			err := load(t, tt.services)
			if tt.wantErr == "" {
				require.NoError(t, err)
				return
			}

			require.ErrorContains(t, err, tt.wantErr)
		})
	}
}

func TestResolveProjectPlacementAffinity(t *testing.T) {
	t.Parallel()

	type rules = []xicAffinityRule

	hard := func(service string) xicAffinityRule { return xicAffinityRule{Service: service} }
	soft := func(service string) xicAffinityRule { return xicAffinityRule{Service: service, Soft: true} }

	svc := func(deploy *types.DeployConfig, affinity, anti rules) types.ServiceConfig {
		return types.ServiceConfig{
			Deploy: deploy,
			Extensions: types.Extensions{"x-incus-compose": map[string]any{
				"placement": map[string]any{"affinity": affinity, "anti-affinity": anti},
			}},
		}
	}

	on := func(replicas int, constraints ...string) *types.DeployConfig {
		return &types.DeployConfig{Replicas: &replicas, Placement: types.Placement{Constraints: constraints}}
	}

	global := func(constraints ...string) *types.DeployConfig {
		return &types.DeployConfig{Mode: "global", Placement: types.Placement{Constraints: constraints}}
	}

	const (
		node1 = "node.hostname == node1"
		node2 = "node.hostname == node2"
		node3 = "node.hostname == node3"
	)

	tests := []struct {
		name      string
		services  types.Services
		scale     map[string]int
		oneOff    string
		locations map[string]string
		pinned    bool
		alone     bool

		want     map[string][]string
		warnings []string
		wantErr  string
	}{
		{
			name:     "no rules leave the member to Incus",
			services: types.Services{"db": svc(nil, nil, nil), "app": svc(nil, nil, nil)},
			want:     map[string][]string{"db": {""}, "app": {""}},
		},
		{
			name:     "hard affinity pins a peer left to Incus",
			services: types.Services{"db": svc(nil, nil, nil), "app": svc(nil, rules{hard("db")}, nil)},
			want:     map[string][]string{"db": {"node1"}, "app": {"node1"}},
		},
		{
			name:     "hard affinity follows a constrained peer round-robin",
			services: types.Services{"db": svc(on(2, "node.hostname != node1"), nil, nil), "app": svc(on(3), rules{hard("db")}, nil)},
			want:     map[string][]string{"db": {"node2", "node3"}, "app": {"node2", "node3", "node2"}},
		},
		{
			name:      "hard affinity follows a running peer",
			services:  types.Services{"db": svc(nil, nil, nil), "app": svc(nil, rules{hard("db")}, nil)},
			locations: map[string]string{"db-1": "node3"},
			want:      map[string][]string{"db": {"node3"}, "app": {"node3"}},
		},
		{
			name:      "a peer running off its constraints goes back to them",
			services:  types.Services{"db": svc(on(1, node2), nil, nil), "app": svc(nil, rules{hard("db")}, nil)},
			locations: map[string]string{"db-1": "node3"},
			want:      map[string][]string{"db": {"node2"}, "app": {"node2"}},
		},
		{
			name:      "a scaled up peer spreads around its running replica",
			services:  types.Services{"db": svc(on(2), nil, nil), "app": svc(nil, rules{hard("db")}, nil)},
			locations: map[string]string{"db-1": "node2"},
			want:      map[string][]string{"db": {"node2", "node1"}, "app": {"node1"}},
		},
		{
			name: "affinity chain is independent of depends_on",
			services: types.Services{
				"db": func() types.ServiceConfig {
					s := svc(on(1, node3), nil, nil)
					s.DependsOn = types.DependsOnConfig{"frontend": {}}
					return s
				}(),
				"backend":  svc(nil, rules{hard("db")}, nil),
				"frontend": svc(nil, rules{hard("backend")}, nil),
			},
			want: map[string][]string{"db": {"node3"}, "backend": {"node3"}, "frontend": {"node3"}},
		},
		{
			name:     "affinity and constraints intersect",
			services: types.Services{"db": svc(on(2, "node.role == database"), nil, nil), "app": svc(on(2, "node.labels.disk == ssd"), rules{hard("db")}, nil)},
			want:     map[string][]string{"db": {"node1", "node2"}, "app": {"node1", "node1"}},
		},
		{
			name:     "affinity to peers on different members",
			services: types.Services{"db": svc(on(1, node1), nil, nil), "cache": svc(on(1, node2), nil, nil), "app": svc(nil, rules{hard("db"), hard("cache")}, nil)},
			wantErr:  `service "app": no online cluster member satisfies its placement (affinity to db, affinity to cache)`,
		},
		{
			name: "max_replicas_per_node holds on the members affinity leaves",
			services: types.Services{
				"db": svc(on(1, node1), nil, nil),
				"app": func() types.ServiceConfig {
					s := svc(on(2), rules{hard("db")}, nil)
					s.Deploy.Placement.MaxReplicas = 1
					return s
				}(),
			},
			wantErr: "exceed max_replicas_per_node (1) across 1 cluster member(s) left by affinity to db",
		},
		{
			name:     "soft affinity fills the peer first, then spills",
			services: types.Services{"db": svc(on(1, node3), nil, nil), "app": svc(on(3), rules{soft("db")}, nil)},
			want:     map[string][]string{"db": {"node3"}, "app": {"node3", "node1", "node2"}},
		},
		{
			name:     "soft affinity yields to constraints",
			services: types.Services{"db": svc(on(1, node3), nil, nil), "app": svc(on(1, node2), rules{soft("db")}, nil)},
			want:     map[string][]string{"db": {"node3"}, "app": {"node2"}},
		},
		{
			name:     "hard anti-affinity excludes the peer",
			services: types.Services{"cache": svc(on(2), nil, nil), "app": svc(on(2), nil, rules{hard("cache")})},
			want:     map[string][]string{"cache": {"node1", "node2"}, "app": {"node3", "node3"}},
		},
		{
			name:     "hard anti-affinity with no member left",
			services: types.Services{"cache": svc(on(3), nil, nil), "app": svc(nil, nil, rules{hard("cache")})},
			wantErr:  `service "app": no online cluster member satisfies its placement (anti-affinity to cache)`,
		},
		{
			name:     "soft anti-affinity takes the peer's members last",
			services: types.Services{"cache": svc(on(2), nil, nil), "app": svc(on(3), nil, rules{soft("cache")})},
			want:     map[string][]string{"cache": {"node1", "node2"}, "app": {"node3", "node1", "node2"}},
		},
		{
			name:     "mutual anti-affinity separates",
			services: types.Services{"a": svc(nil, nil, rules{hard("b")}), "b": svc(nil, nil, rules{hard("a")})},
			want:     map[string][]string{"a": {"node2"}, "b": {"node1"}},
		},
		{
			name:     "anti-affinity wins over affinity",
			services: types.Services{"db": svc(on(1, node1), nil, nil), "cache": svc(on(1, node1), nil, nil), "app": svc(nil, rules{hard("db")}, rules{hard("cache")})},
			wantErr:  `service "app": no online cluster member satisfies its placement (affinity to db, anti-affinity to cache)`,
		},
		{
			name:     "anti-affinity wins over the peer's affinity",
			services: types.Services{"a": svc(nil, rules{hard("b")}, nil), "b": svc(nil, nil, rules{hard("a")})},
			wantErr:  `service "a": no online cluster member satisfies its placement (affinity to b, anti-affinity to b)`,
		},
		{
			name: "soft rules order what hard rules leave",
			services: types.Services{
				"db":      svc(on(3), nil, nil),
				"cache":   svc(on(2, "node.hostname != node1"), nil, nil),
				"logging": svc(on(1, node2), nil, nil),
				"app":     svc(on(3), rules{hard("db"), soft("cache")}, rules{soft("logging")}),
			},
			want: map[string][]string{
				"db": {"node1", "node2", "node3"}, "cache": {"node2", "node3"}, "logging": {"node2"},
				"app": {"node3", "node2", "node1"},
			},
		},
		{
			name:     "affinity to a global service spreads",
			services: types.Services{"agent": svc(global(), nil, nil), "app": svc(on(3), rules{hard("agent")}, nil)},
			want:     map[string][]string{"agent": {"node1", "node2", "node3"}, "app": {"node1", "node2", "node3"}},
		},
		{
			name:     "soft anti-affinity to a global service warns",
			services: types.Services{"agent": svc(global(), nil, nil), "app": svc(nil, nil, rules{soft("agent")})},
			want:     map[string][]string{"agent": {"node1", "node2", "node3"}, "app": {"node1"}},
			warnings: []string{"soft anti-affinity to a global service has no effect (it runs on all nodes)"},
		},
		{
			name:     "hard anti-affinity to a constrained global service",
			services: types.Services{"agent": svc(global("node.role == database"), nil, nil), "app": svc(nil, nil, rules{hard("agent")})},
			want:     map[string][]string{"agent": {"node1", "node2"}, "app": {"node3"}},
		},
		{
			name:     "a global service with rules runs on the members they leave",
			services: types.Services{"cache": svc(on(1, node1), nil, nil), "agent": svc(global(), nil, rules{hard("cache")})},
			want:     map[string][]string{"cache": {"node1"}, "agent": {"node2", "node3"}},
		},
		{
			name:     "a single-node stack ignores rules",
			services: types.Services{"db": svc(nil, nil, nil), "app": svc(nil, rules{hard("db")}, rules{hard("db")})},
			pinned:   true,
			want:     map[string][]string{"db": {"node1"}, "app": {"node1"}},
			warnings: []string{"affinity/anti-affinity rules ignored (stack is pinned to a single node)"},
		},
		{
			name:     "an empty stackPlacement, as standalone and ResourcesNoPlacement use, ignores rules",
			services: types.Services{"db": svc(on(0), nil, nil), "app": svc(nil, rules{hard("db")}, nil)},
			alone:    true,
			want:     map[string][]string{"db": {}, "app": {""}},
		},
		{
			name:     "hard affinity to a service without replicas",
			services: types.Services{"db": svc(on(0), nil, nil), "app": svc(nil, rules{hard("db")}, nil)},
			wantErr:  `service "app": affinity to service "db" which has 0 replicas`,
		},
		{
			name:     "soft affinity to a service without replicas",
			services: types.Services{"db": svc(on(1), nil, nil), "app": svc(nil, rules{soft("db")}, nil)},
			scale:    map[string]int{"db": 0},
			want:     map[string][]string{"db": nil, "app": {""}},
		},
		{
			name:     "a one-off bypasses its service's rules",
			services: types.Services{"db": svc(on(1, node3), nil, nil), "app": svc(nil, rules{hard("db")}, nil)},
			oneOff:   "app",
			want:     map[string][]string{"db": {"node3"}, "app": {"node1"}},
		},
		{
			name:     "a one-off is no peer",
			services: types.Services{"db": svc(on(0), nil, nil), "app": svc(on(1, node1), nil, rules{hard("db")}), "web": svc(nil, rules{hard("db")}, nil)},
			oneOff:   "db",
			want:     map[string][]string{"db": {"node1"}, "app": {"node1"}, "web": {""}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			sp := &stackPlacement{}
			if !tt.alone {
				sp = &stackPlacement{
					clustered:       true,
					serverName:      "node1",
					networkType:     "ovn",
					stackSingleNode: tt.pinned,
					members:         testClusterMembers(),
					serviceRemote:   map[string]bool{},
					locations:       tt.locations,
				}
			}

			for name, service := range tt.services {
				service.Name = name
				tt.services[name] = service

				if sp.clustered {
					sp.serviceRemote[name] = true
				}
			}

			// Repeated, as map order must not show in the result.
			for range 20 {
				placements, warnings, err := resolveProjectPlacement(sp, tt.services, tt.scale, tt.oneOff, false)
				if tt.wantErr != "" {
					require.ErrorContains(t, err, tt.wantErr)
					continue
				}

				require.NoError(t, err)

				got := map[string][]string{}
				for name, placement := range placements {
					got[name] = placement.targets
					assert.Len(t, placement.targets, placement.desired)
				}

				assert.Equal(t, tt.want, got)

				var messages []string
				for _, w := range warnings {
					messages = append(messages, w.message)
				}

				assert.Equal(t, tt.warnings, messages)
			}
		})
	}
}

func TestResourcesAffinityOffCluster(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	err := os.WriteFile(filepath.Join(dir, "compose.yaml"), []byte(`
name: shop
services:
  db: {image: alpine}
  app:
    image: alpine
    deploy: {replicas: 2}
    x-incus-compose: {placement: {affinity: [{service: db}]}}
`), 0o600)
	require.NoError(t, err)

	p, err := New().Load(t.Context(), LoadWorkingDir(dir))
	require.NoError(t, err)

	res, err := p.Resources(t.Context(), client.NewOfflineClient(t.Context(), "test"))
	require.NoError(t, err)

	var targets []string
	for _, r := range res["app"] {
		inst, ok := r.(*client.Instance)
		if ok {
			targets = append(targets, inst.Config.Target)
		}
	}

	assert.Equal(t, []string{"", ""}, targets)
}
