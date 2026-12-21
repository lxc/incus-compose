package project

import (
	"testing"

	"github.com/compose-spec/compose-go/v2/types"
	incusApi "github.com/lxc/incus/v7/shared/api"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lxc/incus-compose/client"
)

func testClusterMembers() []incusApi.ClusterMember {
	return []incusApi.ClusterMember{
		{
			ServerName:   "node1",
			Status:       "Online",
			Architecture: "x86_64",
			ClusterMemberPut: incusApi.ClusterMemberPut{
				Roles:         []string{"database", "database-leader"},
				Groups:        []string{"default", "web"},
				FailureDomain: "az1",
				Config: map[string]string{
					"user.label.disk": "ssd",
					"user.label.tier": "frontend",
				},
			},
		},
		{
			ServerName:   "node2",
			Status:       "Online",
			Architecture: "x86_64",
			ClusterMemberPut: incusApi.ClusterMemberPut{
				Roles:         []string{"database"},
				Groups:        []string{"default", "web"},
				FailureDomain: "az1",
				Config: map[string]string{
					"user.label.disk": "hdd",
					"user.label.tier": "backend",
				},
			},
		},
		{
			ServerName:   "node3",
			Status:       "Online",
			Architecture: "aarch64",
			ClusterMemberPut: incusApi.ClusterMemberPut{
				Roles:         []string{"worker"},
				Groups:        []string{"default", "compute"},
				FailureDomain: "az2",
				Description:   "rack 7",
				Config: map[string]string{
					"user.label.disk": "ssd",
					"user.label.tier": "backend",
				},
			},
		},
		{
			ServerName:   "node4-offline",
			Status:       "Evacuated",
			Architecture: "x86_64",
			ClusterMemberPut: incusApi.ClusterMemberPut{
				Roles:         []string{"worker"},
				Groups:        []string{"default"},
				FailureDomain: "az2",
			},
		},
	}
}

func TestFilterClusterMembers(t *testing.T) {
	t.Parallel()

	members := testClusterMembers()

	t.Run("online only by default", func(t *testing.T) {
		t.Parallel()

		got, err := filterClusterMembers(members, nil)
		require.NoError(t, err)
		require.Len(t, got, 3)
	})

	t.Run("node.hostname and node.id", func(t *testing.T) {
		t.Parallel()

		got, err := filterClusterMembers(members, []string{"node.hostname == node2"})
		require.NoError(t, err)
		require.Len(t, got, 1)
		assert.Equal(t, "node2", got[0].ServerName)

		got, err = filterClusterMembers(members, []string{"node.id != node2"})
		require.NoError(t, err)
		require.Len(t, got, 2)
		assert.Equal(t, "node1", got[0].ServerName)
		assert.Equal(t, "node3", got[1].ServerName)
	})

	t.Run("node.role", func(t *testing.T) {
		t.Parallel()

		got, err := filterClusterMembers(members, []string{"node.role == database"})
		require.NoError(t, err)
		require.Len(t, got, 2)

		got, err = filterClusterMembers(members, []string{"node.role != database"})
		require.NoError(t, err)
		require.Len(t, got, 1)
		assert.Equal(t, "node3", got[0].ServerName)
	})

	t.Run("node.labels", func(t *testing.T) {
		t.Parallel()

		got, err := filterClusterMembers(members, []string{"node.labels.disk == ssd", "node.labels.tier == backend"})
		require.NoError(t, err)
		require.Len(t, got, 1)
		assert.Equal(t, "node3", got[0].ServerName)
	})

	t.Run("node.group and node.failure_domain", func(t *testing.T) {
		t.Parallel()

		got, err := filterClusterMembers(members, []string{"node.group == web"})
		require.NoError(t, err)
		require.Len(t, got, 2)

		got, err = filterClusterMembers(members, []string{"node.failure_domain == az2"})
		require.NoError(t, err)
		require.Len(t, got, 1)
		assert.Equal(t, "node3", got[0].ServerName)
	})

	t.Run("node.architecture and node.description", func(t *testing.T) {
		t.Parallel()

		got, err := filterClusterMembers(members, []string{"node.architecture == aarch64"})
		require.NoError(t, err)
		require.Len(t, got, 1)
		assert.Equal(t, "node3", got[0].ServerName)

		got, err = filterClusterMembers(members, []string{"node.description != rack 7"})
		require.NoError(t, err)
		require.Len(t, got, 2)
		assert.Equal(t, "node1", got[0].ServerName)
		assert.Equal(t, "node2", got[1].ServerName)
	})

	t.Run("node.labels ignores other user keys", func(t *testing.T) {
		t.Parallel()

		plain := []incusApi.ClusterMember{{
			ServerName:       "node1",
			ClusterMemberPut: incusApi.ClusterMemberPut{Config: map[string]string{"user.disk": "ssd"}},
		}}

		got, err := filterClusterMembers(plain, []string{"node.labels.disk == ssd"})
		require.NoError(t, err)
		assert.Empty(t, got)
	})

	t.Run("invalid constraint", func(t *testing.T) {
		t.Parallel()

		_, err := filterClusterMembers(members, []string{"invalid_syntax"})
		require.ErrorContains(t, err, "invalid placement constraint")

		_, err = filterClusterMembers(members, []string{"node.unknown == foo"})
		require.ErrorContains(t, err, "unsupported placement constraint key")
	})
}

func TestOrderClusterMembersSpread(t *testing.T) {
	t.Parallel()

	members := testClusterMembers()[:3] // node1 (az1, ssd), node2 (az1, hdd), node3 (az2, ssd)

	ordered := orderClusterMembers(members, []types.PlacementPreferences{
		{Spread: "node.failure_domain"},
		{Spread: "node.labels.disk"},
	}, "node2")
	require.Len(t, ordered, 3)
	// First bucket az1 (preferredServer node2 first), second bucket az2 (node3), then remaining az1 (node1)
	assert.Equal(t, []string{"node2", "node3", "node1"}, []string{
		ordered[0].ServerName,
		ordered[1].ServerName,
		ordered[2].ServerName,
	})
}

func TestResolveServicePlacementEnv(t *testing.T) {
	t.Parallel()

	members := testClusterMembers()

	t.Run("single replica defaults to connected server on bridge or local storage (#213)", func(t *testing.T) {
		t.Parallel()

		env := clusterPlacementEnv{
			clustered:       true,
			serverName:      "node2",
			networkType:     "bridge",
			remotePool:      false,
			stackSingleNode: true,
			members:         members,
		}
		svc := types.ServiceConfig{Name: "web"}

		desired, targets, warn, err := resolveServicePlacementEnv(env, svc, nil, false)
		require.NoError(t, err)
		assert.False(t, warn)
		assert.Equal(t, 1, desired)
		assert.Equal(t, []string{"node2"}, targets)

		// With OVN + remote storage and no explicit placement, target is left empty for Incus scheduler
		env.networkType = "ovn"
		env.remotePool = true
		env.stackSingleNode = false
		desired, targets, warn, err = resolveServicePlacementEnv(env, svc, nil, false)
		require.NoError(t, err)
		assert.False(t, warn)
		assert.Equal(t, 1, desired)
		assert.Equal(t, []string{""}, targets)
	})

	t.Run("scaling on local storage fails by default and warns with override (#1)", func(t *testing.T) {
		t.Parallel()

		env := clusterPlacementEnv{
			clustered:   true,
			serverName:  "node1",
			networkType: "ovn",
			remotePool:  false,
			members:     members,
		}
		replicas := 2
		svc := types.ServiceConfig{
			Name: "web",
			Deploy: &types.DeployConfig{
				Replicas: &replicas,
			},
		}

		_, _, _, err := resolveServicePlacementEnv(env, svc, nil, false)
		require.ErrorContains(t, err, "cannot deploy multiple replicas on a cluster without shared (remote) storage")

		desired, targets, warn, err := resolveServicePlacementEnv(env, svc, nil, true)
		require.NoError(t, err)
		assert.True(t, warn)
		assert.Equal(t, 2, desired)
		assert.Equal(t, []string{"node1", "node2"}, targets)
	})

	t.Run("deploy.mode global and max_replicas_per_node on remote storage (#1)", func(t *testing.T) {
		t.Parallel()

		env := clusterPlacementEnv{
			clustered:   true,
			serverName:  "node1",
			networkType: "ovn",
			remotePool:  true,
			members:     members,
		}
		svc := types.ServiceConfig{
			Name: "agent",
			Deploy: &types.DeployConfig{
				Mode: "global",
				Placement: types.Placement{
					Constraints: []string{"node.role == database"},
				},
			},
		}

		desired, targets, warn, err := resolveServicePlacementEnv(env, svc, nil, false)
		require.NoError(t, err)
		assert.False(t, warn)
		assert.Equal(t, 2, desired)
		assert.Equal(t, []string{"node1", "node2"}, targets)

		// Exceeding max_replicas_per_node returns an error
		four := 4
		svc.Deploy.Mode = "replicated"
		svc.Deploy.Replicas = &four
		svc.Deploy.Placement.MaxReplicas = 1

		_, _, _, err = resolveServicePlacementEnv(env, svc, nil, false)
		require.ErrorContains(t, err, "exceed max_replicas_per_node")
	})

	t.Run("deploy.restart_policy fallback (#1)", func(t *testing.T) {
		t.Parallel()

		assert.Equal(t, "no", serviceRestartPolicy(types.ServiceConfig{
			Deploy: &types.DeployConfig{RestartPolicy: &types.RestartPolicy{Condition: "none"}},
		}))
		assert.Equal(t, "on-failure", serviceRestartPolicy(types.ServiceConfig{
			Deploy: &types.DeployConfig{RestartPolicy: &types.RestartPolicy{Condition: "on-failure"}},
		}))
		assert.Equal(t, "always", serviceRestartPolicy(types.ServiceConfig{
			Deploy: &types.DeployConfig{RestartPolicy: &types.RestartPolicy{Condition: "any"}},
		}))
		assert.Equal(t, "unless-stopped", serviceRestartPolicy(types.ServiceConfig{
			Restart: "unless-stopped",
			Deploy:  &types.DeployConfig{RestartPolicy: &types.RestartPolicy{Condition: "none"}},
		}))
	})

	t.Run("stackSingleNode prefers existingVolumeTarget over serverName (#310)", func(t *testing.T) {
		t.Parallel()

		env := clusterPlacementEnv{
			clustered:            true,
			serverName:           "node2",
			networkType:          "ovn",
			remotePool:           true,
			stackSingleNode:      true,
			existingVolumeTarget: "node3",
			members: []incusApi.ClusterMember{
				{ServerName: "node1", Status: "Online"},
				{ServerName: "node2", Status: "Online"},
				{ServerName: "node3", Status: "Online"},
			},
		}

		// Even a service on a remote pool co-locates when the stack is single-node.
		desired, targets, warn, err := resolveServicePlacementEnv(env, types.ServiceConfig{Name: "web"}, nil, false)
		require.NoError(t, err)
		assert.False(t, warn)
		assert.Equal(t, 1, desired)
		assert.Equal(t, []string{"node3"}, targets)

		// Without an existing volume target, falls back to serverName.
		env.existingVolumeTarget = ""
		desired, targets, _, err = resolveServicePlacementEnv(env, types.ServiceConfig{Name: "web"}, nil, false)
		require.NoError(t, err)
		assert.Equal(t, 1, desired)
		assert.Equal(t, []string{"node2"}, targets)

		// Explicit placement constraint still wins over existingVolumeTarget.
		env.existingVolumeTarget = "node3"
		svc := types.ServiceConfig{
			Name: "web",
			Deploy: &types.DeployConfig{
				Placement: types.Placement{
					Constraints: []string{"node.hostname == node1"},
				},
			},
		}
		desired, targets, _, err = resolveServicePlacementEnv(env, svc, nil, false)
		require.NoError(t, err)
		assert.Equal(t, 1, desired)
		assert.Equal(t, []string{"node1"}, targets)
	})
}

func TestExistingStackVolumeTarget(t *testing.T) {
	t.Parallel()

	makeProject := func() *types.Project {
		return &types.Project{
			Name: "shop",
			Services: types.Services{
				"db": {
					Name: "db",
					ContainerSpec: types.ContainerSpec{
						Volumes: []types.ServiceVolumeConfig{
							{Type: "volume", Source: "data", Target: "/var/lib/db"},
							{Type: "volume", Source: "renamed", Target: "/renamed"},
							{Type: "volume", Source: "ext", Target: "/ext"},
						},
					},
				},
				"web": {
					Name: "web",
					ContainerSpec: types.ContainerSpec{
						Volumes: []types.ServiceVolumeConfig{
							{Type: "bind", Source: "./html", Target: "/srv/www"},
						},
					},
				},
			},
			Volumes: types.Volumes{
				"data":    {Name: "shop_data"},
				"renamed": {Name: "custom_name"},
				"ext":     {Name: "raw_ext", External: true},
			},
		}
	}

	t.Run("matches named, override, external, seeded bind, and auto volumes", func(t *testing.T) {
		t.Parallel()

		p := makeProject()
		cases := []struct {
			name string
			vols []incusApi.StorageVolume
		}{
			{
				name: "named volume",
				vols: []incusApi.StorageVolume{{Name: "vol-data", Location: "node3"}},
			},
			{
				name: "override volume name",
				vols: []incusApi.StorageVolume{{Name: "vol-custom-name", Location: "node3"}},
			},
			{
				name: "external volume",
				vols: []incusApi.StorageVolume{{Name: "raw_ext", Location: "node3"}},
			},
			{
				name: "seeded bind volume",
				vols: []incusApi.StorageVolume{{Name: client.StorageVolumeIncusName("bind-./html", false, ""), Location: "node3"}},
			},
			{
				name: "auto volume by label",
				vols: []incusApi.StorageVolume{{
					Name:     "vol-auto-web-var-cache",
					Location: "node3",
					StorageVolumePut: incusApi.StorageVolumePut{
						Config: map[string]string{client.PrefetchVolumeServiceKey: "web"},
					},
				}},
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				got, err := existingStackVolumeTarget(p.Name, p.Services, p.Volumes, "local", map[string][]incusApi.StorageVolume{"local": tc.vols})
				require.NoError(t, err)
				assert.Equal(t, "node3", got)
			})
		}
	})

	t.Run("duplicate volume across members returns error", func(t *testing.T) {
		t.Parallel()

		p := makeProject()
		_, err := existingStackVolumeTarget(p.Name, p.Services, p.Volumes, "local", map[string][]incusApi.StorageVolume{
			"local": {
				{Name: "vol-data", Location: "node1"},
				{Name: "vol-data", Location: "node2"},
			},
		})
		require.Error(t, err)
		assert.ErrorContains(t, err, "node1")
		assert.ErrorContains(t, err, "node2")
	})

	t.Run("distinct volumes on different members returns error", func(t *testing.T) {
		t.Parallel()

		p := makeProject()
		_, err := existingStackVolumeTarget(p.Name, p.Services, p.Volumes, "local", map[string][]incusApi.StorageVolume{
			"local": {
				{Name: "vol-data", Location: "node1"},
				{Name: "vol-custom-name", Location: "node2"},
			},
		})
		require.Error(t, err)
		assert.ErrorContains(t, err, "node1")
		assert.ErrorContains(t, err, "node2")
	})
}

func TestStackNeedsSingleNode(t *testing.T) {
	t.Parallel()

	allRemote := map[string]bool{"web": true, "db": true}
	mixedStorage := map[string]bool{"web": true, "db": false}

	assert.False(t, stackNeedsSingleNode("ovn", "auto", nil, allRemote))
	assert.True(t, stackNeedsSingleNode("bridge", "auto", nil, allRemote))
	assert.True(t, stackNeedsSingleNode("ovn", "bridge", nil, allRemote))
	assert.True(t, stackNeedsSingleNode("ovn", "auto", types.Networks{"front": {Driver: "bridge"}}, allRemote))
	assert.True(t, stackNeedsSingleNode("ovn", "auto", nil, mixedStorage))
}
