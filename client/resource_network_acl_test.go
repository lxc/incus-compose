package client

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"

	incusApi "github.com/lxc/incus/v7/shared/api"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lxc/incus-compose/shared"
)

func TestACLNames(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		value string
		want  []string
	}{
		{name: "empty", value: "", want: []string{}},
		{name: "one", value: "web", want: []string{"web"}},
		{name: "two", value: "web,db", want: []string{"web", "db"}},
		{name: "spaces and empties", value: " web , , db ", want: []string{"web", "db"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, aclNames(tt.value))
		})
	}
}

func TestSanitizePeerName(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "default-frontend", SanitizePeerName("default", "frontend"))
	assert.Equal(t, "other-proj-my-net", SanitizePeerName("other_proj", "my_net"))

	long := SanitizePeerName(strings.Repeat("a", 40), strings.Repeat("b", 40))
	assert.LessOrEqual(t, len(long), MaxIncusNameLen)
}

// TestNetworkACL pins that a network's ACL is created, attached to
// security.acls, and removed with the network.
func TestNetworkACL(t *testing.T) {
	t.Parallel()
	skipLocal(t)
	ctx := t.Context()

	c := newRandomTestClient(t, "net-acl-")

	acl := &incusApi.NetworkACLsPost{
		NetworkACLPost: incusApi.NetworkACLPost{Name: "web-acl"},
		NetworkACLPut: incusApi.NetworkACLPut{
			Ingress: []incusApi.NetworkACLRule{{
				Action:          "allow",
				State:           "enabled",
				Protocol:        "tcp",
				DestinationPort: "5432",
			}},
		},
	}

	res, err := c.Resource(KindNetwork, "acl-net", &NetworkConfig{ACL: acl})
	require.NoError(t, err)

	net, ok := res.(*Network)
	require.True(t, ok)
	require.NoError(t, RunAction(ctx, net, ActionEnsure, OptionCreate()))
	require.NoError(t, RunAction(ctx, net, ActionStart))

	conn, err := c.Connection()
	require.NoError(t, err)

	got, _, err := conn.GetNetworkACL(ctx, net.IncusProject(), "web-acl")
	require.NoError(t, err)
	require.Len(t, got.Ingress, 1)
	assert.Equal(t, "5432", got.Ingress[0].DestinationPort)

	nw, _, err := conn.GetNetwork(ctx, net.IncusProject(), net.IncusName())
	require.NoError(t, err)
	assert.Contains(t, aclNames(nw.Config["security.acls"]), "web-acl", "the ACL must be attached")

	require.NoError(t, RunAction(ctx, net, ActionDelete))

	_, _, err = conn.GetNetworkACL(ctx, net.IncusProject(), "web-acl")
	assert.True(t, incusApi.StatusErrorCheck(err, http.StatusNotFound), "the ACL must go with the network, got %v", err)
}

// TestNetworkDefaultACL pins the docker-compose-parity posture every OVN
// network gets: same-network reachable, nothing else in, outbound open.
func TestNetworkDefaultACL(t *testing.T) {
	t.Parallel()
	skipLocal(t)
	ctx := t.Context()

	gc, err := NewTestClient(testContext(t))
	require.NoError(t, err)

	ovn, err := gc.DetectOVN()
	require.NoError(t, err)

	if !ovn {
		t.Skip("no OVN on this server")
	}

	name := "net-default-acl-" + strings.ToLower(shared.RandString(12))

	c, err := gc.EnsureProject(name, EnsureProjectWithCreate(), EnsureProjectWithNetworkDriver("ovn"))
	require.NoError(t, err)
	require.NoError(t, c.Open())
	deleteProjectOnCleanup(t, gc, name)
	t.Cleanup(func() { _ = c.Done() })

	res, err := c.Resource(KindNetwork, "net", &NetworkConfig{Type: "ovn"})
	require.NoError(t, err)

	net, ok := res.(*Network)
	require.True(t, ok)
	require.NoError(t, RunAction(ctx, net, ActionEnsure, OptionCreate()))
	require.NoError(t, RunAction(ctx, net, ActionStart))

	conn, err := c.Connection()
	require.NoError(t, err)

	acl, _, err := conn.GetNetworkACL(ctx, net.IncusProject(), net.defaultACLName())
	require.NoError(t, err)
	require.Len(t, acl.Ingress, 1)
	assert.Equal(t, "@internal", acl.Ingress[0].Source)

	nw, _, err := conn.GetNetwork(ctx, net.IncusProject(), net.IncusName())
	require.NoError(t, err)
	assert.Contains(t, aclNames(nw.Config["security.acls"]), net.defaultACLName())
	assert.Equal(t, "reject", nw.Config["security.acls.default.ingress.action"])
	assert.Equal(t, "allow", nw.Config["security.acls.default.egress.action"])
}

// TestNetworkPeer pins that a mutual peer relationship is created on both
// networks and removed with them. OVN only: bridge has no peers.
func TestNetworkPeer(t *testing.T) {
	t.Parallel()
	skipLocal(t)
	ctx := t.Context()

	gc, err := NewTestClient(testContext(t))
	require.NoError(t, err)

	ovn, err := gc.DetectOVN()
	require.NoError(t, err)

	if !ovn {
		t.Skip("no OVN on this server")
	}

	name := "net-peer-" + strings.ToLower(shared.RandString(12))

	c, err := gc.EnsureProject(name, EnsureProjectWithCreate(), EnsureProjectWithNetworkDriver("ovn"))
	require.NoError(t, err)
	require.NoError(t, c.Open())
	deleteProjectOnCleanup(t, gc, name)
	t.Cleanup(func() { _ = c.Done() })

	aRes, err := c.Resource(KindNetwork, "net-a", &NetworkConfig{Type: "ovn"})
	require.NoError(t, err)
	bRes, err := c.Resource(KindNetwork, "net-b", &NetworkConfig{Type: "ovn"})
	require.NoError(t, err)

	netA, ok := aRes.(*Network)
	require.True(t, ok)
	netB, ok := bRes.(*Network)
	require.True(t, ok)

	netA.Config.Peers = []incusApi.NetworkPeersPost{{
		Name:          "to-b",
		TargetProject: c.IncusProject(),
		TargetNetwork: netB.IncusName(),
	}}
	netB.Config.Peers = []incusApi.NetworkPeersPost{{
		Name:          "to-a",
		TargetProject: c.IncusProject(),
		TargetNetwork: netA.IncusName(),
	}}

	require.NoError(t, RunAction(ctx, netA, ActionEnsure, OptionCreate()))
	require.NoError(t, RunAction(ctx, netB, ActionEnsure, OptionCreate()))
	require.NoError(t, RunAction(ctx, netA, ActionStart))
	require.NoError(t, RunAction(ctx, netB, ActionStart))

	conn, err := c.Connection()
	require.NoError(t, err)

	peer, _, err := conn.GetNetworkPeer(ctx, netA.IncusProject(), netA.IncusName(), "to-b")
	require.NoError(t, err)
	assert.Equal(t, incusApi.NetworkStatusCreated, peer.Status, "both sides must exist for the relationship to be created")

	require.NoError(t, RunAction(ctx, netB, ActionDelete))
	require.NoError(t, RunAction(ctx, netA, ActionDelete))

	_, _, err = conn.GetNetworkPeer(ctx, netA.IncusProject(), netA.IncusName(), "to-b")
	assert.True(t, incusApi.StatusErrorCheck(err, http.StatusNotFound), "the peer must go with the network, got %v", err)
}

func TestIsConcurrencyConflict(t *testing.T) {
	t.Parallel()

	assert.False(t, isConcurrencyConflict(nil))
	assert.False(t, isConcurrencyConflict(errors.New("something else")))
	assert.True(t, isConcurrencyConflict(errors.New("referential integrity violation: table logical_switch")))
	assert.True(t, isConcurrencyConflict(errors.New("constraint violation: transaction causes multiple rows")))
	assert.True(t, isConcurrencyConflict(errors.New("detaching network ACLs: Failed removing default routes: object not found")))
	assert.True(t, isConcurrencyConflict(errors.New("detaching network ACLs: Failed removing internal subnet routes: object not found")))
	assert.True(t, isConcurrencyConflict(errors.New("detaching network ACLs: Failed removing existing router SNAT rules: object not found")))
	assert.True(t, isConcurrencyConflict(errors.New("detaching network ACLs: Failed to retrieve currently set routes on network ic-abc")))
	assert.True(t, isConcurrencyConflict(errors.New(`Failed applying ACL "a-default" rules to port group "incus_acl1_egress": object not found`)))
	assert.True(t, isConcurrencyConflict(incusApi.StatusErrorf(http.StatusPreconditionFailed, "precondition failed")))
	assert.True(t, isConcurrencyConflict(incusApi.StatusErrorf(http.StatusConflict, "conflict")))
}

func TestNetworkACL_ConcurrentAttachAndDetach(t *testing.T) {
	t.Parallel()
	skipLocal(t)
	ctx := t.Context()

	gc, err := NewTestClient(testContext(t))
	require.NoError(t, err)

	ovn, err := gc.DetectOVN()
	require.NoError(t, err)

	if !ovn {
		t.Skip("no OVN on this server")
	}

	projectName := "net-acl-race-" + strings.ToLower(shared.RandString(12))

	c, err := gc.EnsureProject(projectName, EnsureProjectWithCreate(), EnsureProjectWithNetworkDriver("ovn"))
	require.NoError(t, err)
	require.NoError(t, c.Open())
	deleteProjectOnCleanup(t, gc, projectName)
	t.Cleanup(func() { _ = c.Done() })

	name := "net-race"

	baseRes, err := c.Resource(KindNetwork, name, &NetworkConfig{Type: "ovn"})
	require.NoError(t, err)
	require.NoError(t, RunAction(ctx, baseRes, ActionEnsure, OptionCreate()))

	const workers = 4
	nets := make([]*Network, workers)
	for i := range nets {
		acl := &incusApi.NetworkACLsPost{
			NetworkACLPost: incusApi.NetworkACLPost{Name: fmt.Sprintf("worker-%d-acl", i)},
			NetworkACLPut: incusApi.NetworkACLPut{
				Ingress: []incusApi.NetworkACLRule{{
					Action: "allow",
					State:  "enabled",
					Source: "@internal",
				}},
			},
		}

		workerClient := c.Clone()
		r, err := workerClient.Resource(KindNetwork, name, &NetworkConfig{
			Type: "ovn",
			ACL:  acl,
		})
		require.NoError(t, err)
		net, ok := r.(*Network)
		require.True(t, ok)
		nets[i] = net
	}

	var wg sync.WaitGroup
	errs := make([]error, workers)
	start := make(chan struct{})

	for i, net := range nets {
		wg.Add(1)
		go func(idx int, n *Network) {
			defer wg.Done()
			<-start
			err := RunAction(ctx, n, ActionEnsure, OptionCreate())
			if err == nil {
				err = RunAction(ctx, n, ActionStart)
			}
			errs[idx] = err
		}(i, net)
	}

	close(start)
	wg.Wait()

	for i, err := range errs {
		require.NoError(t, err, "worker %d ensure failed", i)
	}

	conn, err := c.Connection()
	require.NoError(t, err)

	nw, _, err := conn.GetNetwork(ctx, nets[0].IncusProject(), nets[0].IncusName())
	require.NoError(t, err)

	currentACLs := aclNames(nw.Config["security.acls"])
	for i := range nets {
		assert.Contains(t, currentACLs, fmt.Sprintf("worker-%d-acl", i))
	}

	startDetach := make(chan struct{})
	for i, net := range nets {
		wg.Add(1)
		go func(idx int, n *Network) {
			defer wg.Done()
			<-startDetach
			errs[idx] = n.RemoveACL(ctx, fmt.Sprintf("worker-%d-acl", idx))
		}(i, net)
	}

	close(startDetach)
	wg.Wait()

	for i, err := range errs {
		require.NoError(t, err, "worker %d detach failed", i)
	}

	nw, _, err = conn.GetNetwork(ctx, nets[0].IncusProject(), nets[0].IncusName())
	require.NoError(t, err)

	remainingACLs := aclNames(nw.Config["security.acls"])
	for i := range nets {
		assert.NotContains(t, remainingACLs, fmt.Sprintf("worker-%d-acl", i))
	}
}

func TestNetworkACLNetworks_Bridge(t *testing.T) {
	t.Parallel()
	skipLocal(t)
	ctx := t.Context()

	c := newRandomTestClient(t, "net-acl-br-")

	frontRes, err := c.Resource(KindNetwork, "frontend", &NetworkConfig{Type: "bridge"})
	require.NoError(t, err)
	frontNet, ok := frontRes.(*Network)
	require.True(t, ok)

	acl := &incusApi.NetworkACLsPost{
		NetworkACLPost: incusApi.NetworkACLPost{Name: "backend-acl"},
		NetworkACLPut: incusApi.NetworkACLPut{
			Ingress: []incusApi.NetworkACLRule{{
				Action:          "allow",
				State:           "enabled",
				Source:          "frontend",
				Protocol:        "tcp",
				DestinationPort: "5432",
			}},
		},
	}

	backRes, err := c.Resource(KindNetwork, "backend", &NetworkConfig{
		Type:        "bridge",
		ACL:         acl,
		ACLNetworks: map[string]*Network{"frontend": frontNet},
	})
	require.NoError(t, err)
	backNet, ok := backRes.(*Network)
	require.True(t, ok)

	require.NoError(t, RunAction(ctx, frontNet, ActionEnsure, OptionCreate()))
	require.NoError(t, RunAction(ctx, backNet, ActionEnsure, OptionCreate()))
	require.NoError(t, RunAction(ctx, frontNet, ActionStart))
	require.NoError(t, RunAction(ctx, backNet, ActionStart))

	subnets, err := frontNet.Subnets(ctx)
	require.NoError(t, err)
	require.NotEmpty(t, subnets)

	conn, err := c.Connection()
	require.NoError(t, err)

	got, _, err := conn.GetNetworkACL(ctx, backNet.IncusProject(), "backend-acl")
	require.NoError(t, err)
	require.Len(t, got.Ingress, 1)
	assert.Equal(t, strings.Join(subnets, ","), got.Ingress[0].Source)

	require.NoError(t, RunAction(ctx, backNet, ActionDelete))
	require.NoError(t, RunAction(ctx, frontNet, ActionDelete))
}

func TestNetworkACLNetworks_OVN(t *testing.T) {
	t.Parallel()
	skipLocal(t)
	ctx := t.Context()

	gc, err := NewTestClient(testContext(t))
	require.NoError(t, err)

	ovn, err := gc.DetectOVN()
	require.NoError(t, err)

	if !ovn {
		t.Skip("no OVN on this server")
	}

	name := "net-acl-ovn-" + strings.ToLower(shared.RandString(12))

	c, err := gc.EnsureProject(name, EnsureProjectWithCreate(), EnsureProjectWithNetworkDriver("ovn"))
	require.NoError(t, err)
	require.NoError(t, c.Open())
	deleteProjectOnCleanup(t, gc, name)
	t.Cleanup(func() { _ = c.Done() })

	frontRes, err := c.Resource(KindNetwork, "frontend", &NetworkConfig{Type: "ovn"})
	require.NoError(t, err)
	frontNet, ok := frontRes.(*Network)
	require.True(t, ok)

	acl := &incusApi.NetworkACLsPost{
		NetworkACLPost: incusApi.NetworkACLPost{Name: "backend-acl"},
		NetworkACLPut: incusApi.NetworkACLPut{
			Ingress: []incusApi.NetworkACLRule{{
				Action:          "allow",
				State:           "enabled",
				Source:          "frontend",
				Protocol:        "tcp",
				DestinationPort: "5432",
			}},
		},
	}

	backRes, err := c.Resource(KindNetwork, "backend", &NetworkConfig{
		Type:        "ovn",
		ACL:         acl,
		ACLNetworks: map[string]*Network{"frontend": frontNet},
	})
	require.NoError(t, err)
	backNet, ok := backRes.(*Network)
	require.True(t, ok)

	require.NoError(t, RunAction(ctx, frontNet, ActionEnsure, OptionCreate()))
	require.NoError(t, RunAction(ctx, backNet, ActionEnsure, OptionCreate()))
	require.NoError(t, RunAction(ctx, frontNet, ActionStart))
	require.NoError(t, RunAction(ctx, backNet, ActionStart))

	wantPeer := SanitizePeerName(frontNet.IncusProject(), frontNet.IncusName())
	wantRecip := SanitizePeerName(backNet.IncusProject(), backNet.IncusName())

	conn, err := c.Connection()
	require.NoError(t, err)

	got, _, err := conn.GetNetworkACL(ctx, backNet.IncusProject(), "backend-acl")
	require.NoError(t, err)
	require.Len(t, got.Ingress, 1)
	assert.Equal(t, "@"+backNet.IncusName()+"/"+wantPeer, got.Ingress[0].Source)

	peer, _, err := conn.GetNetworkPeer(ctx, backNet.IncusProject(), backNet.IncusName(), wantPeer)
	require.NoError(t, err)
	assert.Equal(t, incusApi.NetworkStatusCreated, peer.Status)

	recip, _, err := conn.GetNetworkPeer(ctx, frontNet.IncusProject(), frontNet.IncusName(), wantRecip)
	require.NoError(t, err)
	assert.Equal(t, incusApi.NetworkStatusCreated, recip.Status)

	require.NoError(t, RunAction(ctx, backNet, ActionDelete))
	require.NoError(t, RunAction(ctx, frontNet, ActionDelete))
}

func TestNetworkStart_RejectsGlobalNetwork(t *testing.T) {
	t.Parallel()
	skipLocal(t)
	ctx := t.Context()

	gc, err := NewTestClient(testContext(t))
	require.NoError(t, err)

	gc.config.GlobalNetwork = "icompose0"

	ovn, err := gc.DetectOVN()
	require.NoError(t, err)

	if !ovn {
		t.Skip("no OVN on this server")
	}

	name := "net-acl-global-" + strings.ToLower(shared.RandString(12))

	c, err := gc.EnsureProject(name, EnsureProjectWithCreate(), EnsureProjectWithNetworkDriver("ovn"))
	require.NoError(t, err)
	require.NoError(t, c.Open())
	deleteProjectOnCleanup(t, gc, name)
	t.Cleanup(func() { _ = c.Done() })

	globalClient, err := gc.EnsureProject(gc.GlobalProject(), EnsureProjectWithCreate())
	require.NoError(t, err)

	globalRes, err := globalClient.Resource(KindNetwork, "icompose0", &NetworkConfig{External: true})
	require.NoError(t, err)
	globalNet, ok := globalRes.(*Network)
	require.True(t, ok)

	for _, ref := range []string{gc.GlobalProject() + ":icompose0", "dns-alias"} {
		t.Run(ref, func(t *testing.T) {
			netName := "app-" + strings.ToLower(shared.RandString(6))
			acl := &incusApi.NetworkACLsPost{
				NetworkACLPost: incusApi.NetworkACLPost{Name: netName + "-acl"},
				NetworkACLPut: incusApi.NetworkACLPut{
					Egress: []incusApi.NetworkACLRule{{
						Action:          "allow",
						State:           "enabled",
						Destination:     ref,
						Protocol:        "udp",
						DestinationPort: "53",
					}},
				},
			}

			res, err := c.Resource(KindNetwork, netName, &NetworkConfig{
				Type:        "ovn",
				ACL:         acl,
				ACLNetworks: map[string]*Network{ref: globalNet},
			})
			require.NoError(t, err)
			appNet, ok := res.(*Network)
			require.True(t, ok)

			require.NoError(t, RunAction(ctx, appNet, ActionEnsure, OptionCreate()))

			err = RunAction(ctx, appNet, ActionStart)
			require.ErrorIs(t, err, ErrACLInternalNetwork)

			var cErr *Error
			require.ErrorAs(t, err, &cErr)
			assert.Equal(t, SeverityError, cErr.Severity())

			require.NoError(t, RunAction(ctx, appNet, ActionDelete))
		})
	}
}

func TestNetworkStart_ReusesExistingPeerName(t *testing.T) {
	t.Parallel()
	skipLocal(t)
	ctx := t.Context()

	gc, err := NewTestClient(testContext(t))
	require.NoError(t, err)

	ovn, err := gc.DetectOVN()
	require.NoError(t, err)

	if !ovn {
		t.Skip("no OVN on this server")
	}

	name := "net-acl-peername-" + strings.ToLower(shared.RandString(12))

	c, err := gc.EnsureProject(name, EnsureProjectWithCreate(), EnsureProjectWithNetworkDriver("ovn"))
	require.NoError(t, err)
	require.NoError(t, c.Open())
	deleteProjectOnCleanup(t, gc, name)
	t.Cleanup(func() { _ = c.Done() })

	netARes, err := c.Resource(KindNetwork, "neta", &NetworkConfig{Type: "ovn"})
	require.NoError(t, err)
	netA, ok := netARes.(*Network)
	require.True(t, ok)

	require.NoError(t, RunAction(ctx, netA, ActionEnsure, OptionCreate()))
	require.NoError(t, RunAction(ctx, netA, ActionStart))

	acl := &incusApi.NetworkACLsPost{
		NetworkACLPost: incusApi.NetworkACLPost{Name: "netb-acl"},
		NetworkACLPut: incusApi.NetworkACLPut{
			Egress: []incusApi.NetworkACLRule{{
				Action:          "allow",
				State:           "enabled",
				Destination:     "neta",
				Protocol:        "tcp",
				DestinationPort: "5432",
			}},
		},
	}

	netBRes, err := c.Resource(KindNetwork, "netb", &NetworkConfig{
		Type:        "ovn",
		ACL:         acl,
		ACLNetworks: map[string]*Network{"neta": netA},
		Peers: []incusApi.NetworkPeersPost{{
			Name:          "custom_peer_name",
			TargetProject: netA.IncusProject(),
			TargetNetwork: netA.IncusName(),
		}},
	})
	require.NoError(t, err)
	netB, ok := netBRes.(*Network)
	require.True(t, ok)

	require.NoError(t, RunAction(ctx, netB, ActionEnsure, OptionCreate()))
	require.NoError(t, RunAction(ctx, netB, ActionStart))

	conn, err := c.Connection()
	require.NoError(t, err)

	got, _, err := conn.GetNetworkACL(ctx, netB.IncusProject(), "netb-acl")
	require.NoError(t, err)
	require.Len(t, got.Egress, 1)
	assert.Equal(t, "@"+netB.IncusName()+"/custom-peer-name", got.Egress[0].Destination)

	peer, _, err := conn.GetNetworkPeer(ctx, netB.IncusProject(), netB.IncusName(), "custom-peer-name")
	require.NoError(t, err)
	assert.Equal(t, incusApi.NetworkStatusCreated, peer.Status)

	require.NoError(t, RunAction(ctx, netB, ActionDelete))
	require.NoError(t, RunAction(ctx, netA, ActionDelete))
}

func TestNetworkDeletePeers_ErroredReciprocal(t *testing.T) {
	t.Parallel()
	skipLocal(t)
	ctx := t.Context()

	gc, err := NewTestClient(testContext(t))
	require.NoError(t, err)

	ovn, err := gc.DetectOVN()
	require.NoError(t, err)

	if !ovn {
		t.Skip("no OVN on this server")
	}

	name := "net-acl-errored-" + strings.ToLower(shared.RandString(12))

	c, err := gc.EnsureProject(name, EnsureProjectWithCreate(), EnsureProjectWithNetworkDriver("ovn"))
	require.NoError(t, err)
	require.NoError(t, c.Open())
	deleteProjectOnCleanup(t, gc, name)
	t.Cleanup(func() { _ = c.Done() })

	netARes, err := c.Resource(KindNetwork, "neta", &NetworkConfig{Type: "ovn"})
	require.NoError(t, err)
	netA, ok := netARes.(*Network)
	require.True(t, ok)

	acl := &incusApi.NetworkACLsPost{
		NetworkACLPost: incusApi.NetworkACLPost{Name: "netb-acl"},
		NetworkACLPut: incusApi.NetworkACLPut{
			Egress: []incusApi.NetworkACLRule{{
				Action:          "allow",
				State:           "enabled",
				Destination:     "neta",
				Protocol:        "tcp",
				DestinationPort: "5432",
			}},
		},
	}

	netBRes, err := c.Resource(KindNetwork, "netb", &NetworkConfig{
		Type:        "ovn",
		ACL:         acl,
		ACLNetworks: map[string]*Network{"neta": netA},
	})
	require.NoError(t, err)
	netB, ok := netBRes.(*Network)
	require.True(t, ok)

	require.NoError(t, RunAction(ctx, netA, ActionEnsure, OptionCreate()))
	require.NoError(t, RunAction(ctx, netB, ActionEnsure, OptionCreate()))
	require.NoError(t, RunAction(ctx, netA, ActionStart))
	require.NoError(t, RunAction(ctx, netB, ActionStart))

	conn, err := c.Connection()
	require.NoError(t, err)

	// Detach ACL and delete netB's local peer so netA's mate becomes ERRORED with
	// empty TargetProject/TargetNetwork.
	require.NoError(t, netB.deleteACLs(ctx))
	localPeer := SanitizePeerName(netA.IncusProject(), netA.IncusName())
	require.NoError(t, conn.DeleteNetworkPeer(ctx, netB.IncusProject(), netB.IncusName(), localPeer))

	recipName := SanitizePeerName(netB.IncusProject(), netB.IncusName())
	erroredPeer, _, err := conn.GetNetworkPeer(ctx, netA.IncusProject(), netA.IncusName(), recipName)
	require.NoError(t, err)
	assert.Equal(t, incusApi.NetworkStatusErrored, erroredPeer.Status)
	assert.Empty(t, erroredPeer.TargetProject)
	assert.Empty(t, erroredPeer.TargetNetwork)

	require.NoError(t, RunAction(ctx, netB, ActionDelete))

	remaining, err := conn.GetNetworkPeers(ctx, netA.IncusProject(), netA.IncusName())
	require.NoError(t, err)
	assert.Empty(t, remaining)

	require.NoError(t, RunAction(ctx, netA, ActionDelete))
}

func TestNetworkEnsurePeer_ExternalOVN(t *testing.T) {
	t.Parallel()
	skipLocal(t)
	ctx := t.Context()

	gc, err := NewTestClient(testContext(t))
	require.NoError(t, err)

	ovn, err := gc.DetectOVN()
	require.NoError(t, err)

	if !ovn {
		t.Skip("no OVN on this server")
	}

	name := "net-peer-ext-" + strings.ToLower(shared.RandString(12))

	c, err := gc.EnsureProject(name, EnsureProjectWithCreate(), EnsureProjectWithNetworkDriver("ovn"))
	require.NoError(t, err)
	require.NoError(t, c.Open())
	deleteProjectOnCleanup(t, gc, name)
	t.Cleanup(func() { _ = c.Done() })

	conn, err := c.Connection()
	require.NoError(t, err)

	defaultNets, err := conn.GetNetworks(ctx, incusApi.ProjectDefaultName)
	require.NoError(t, err)

	var uplink string
	for _, n := range defaultNets {
		if (n.Type == "bridge" || n.Type == "physical") && (n.Config["ipv4.ovn.ranges"] != "" || n.Config["ipv6.ovn.ranges"] != "") {
			uplink = n.Name
			break
		}
	}
	require.NotEmpty(t, uplink, "OVN server must have an uplink network in default")

	// Create the external OVN network directly via Incus, outside incus-compose.
	require.NoError(t, conn.CreateNetwork(ctx, c.IncusProject(), incusApi.NetworksPost{
		Name: "ext",
		Type: "ovn",
		NetworkPut: incusApi.NetworkPut{
			Config: map[string]string{"network": uplink},
		},
	}, nil))

	peerNetRes, err := c.Resource(KindNetwork, "other", &NetworkConfig{Type: "ovn", OverrideName: "other"})
	require.NoError(t, err)
	peerNet, ok := peerNetRes.(*Network)
	require.True(t, ok)
	require.NoError(t, RunAction(ctx, peerNet, ActionEnsure, OptionCreate()))

	extRes, err := c.Resource(KindNetwork, "ext", &NetworkConfig{External: true})
	require.NoError(t, err)
	extNet, ok := extRes.(*Network)
	require.True(t, ok)
	require.True(t, extNet.Config.External)

	require.NoError(t, RunAction(ctx, extNet, ActionEnsure))
	require.NoError(t, RunAction(ctx, extNet, ActionStart))

	incusExt, _, err := conn.GetNetwork(ctx, extNet.IncusProject(), extNet.IncusName())
	require.NoError(t, err)
	assert.Empty(t, incusExt.Config["security.acls"], "Start on an external network must not attach ACLs")

	t.Run("creates and removes peer on external network", func(t *testing.T) {
		peerName := "ext-other-peer"

		require.NoError(t, peerNet.EnsurePeer(ctx, incusApi.NetworkPeersPost{
			Name:          peerName,
			TargetProject: extNet.IncusProject(),
			TargetNetwork: extNet.IncusName(),
		}))
		require.NoError(t, extNet.EnsurePeer(ctx, incusApi.NetworkPeersPost{
			Name:          peerName,
			TargetProject: peerNet.IncusProject(),
			TargetNetwork: peerNet.IncusName(),
		}))

		extPeer, _, err := conn.GetNetworkPeer(ctx, extNet.IncusProject(), extNet.IncusName(), peerName)
		require.NoError(t, err)
		assert.Equal(t, incusApi.NetworkStatusCreated, extPeer.Status)

		otherPeer, _, err := conn.GetNetworkPeer(ctx, peerNet.IncusProject(), peerNet.IncusName(), peerName)
		require.NoError(t, err)
		assert.Equal(t, incusApi.NetworkStatusCreated, otherPeer.Status)

		require.NoError(t, extNet.RemovePeer(ctx, peerName))
		require.NoError(t, peerNet.RemovePeer(ctx, peerName))

		_, _, err = conn.GetNetworkPeer(ctx, extNet.IncusProject(), extNet.IncusName(), peerName)
		require.Error(t, err)
		assert.True(t, incusApi.StatusErrorCheck(err, http.StatusNotFound))
	})

	t.Run("preserves existing healthy peer under another name", func(t *testing.T) {
		customName := "user-custom-peer"

		require.NoError(t, conn.CreateNetworkPeer(ctx, extNet.IncusProject(), extNet.IncusName(), incusApi.NetworkPeersPost{
			Name:          customName,
			TargetProject: peerNet.IncusProject(),
			TargetNetwork: peerNet.IncusName(),
		}))
		t.Cleanup(func() {
			_ = conn.DeleteNetworkPeer(ctx, extNet.IncusProject(), extNet.IncusName(), customName)
		})

		require.NoError(t, extNet.EnsurePeer(ctx, incusApi.NetworkPeersPost{
			Name:          "different-dns-name",
			TargetProject: peerNet.IncusProject(),
			TargetNetwork: peerNet.IncusName(),
		}))

		got, _, err := conn.GetNetworkPeer(ctx, extNet.IncusProject(), extNet.IncusName(), customName)
		require.NoError(t, err)
		assert.Equal(t, customName, got.Name)

		_, _, err = conn.GetNetworkPeer(ctx, extNet.IncusProject(), extNet.IncusName(), "different-dns-name")
		require.Error(t, err)
		assert.True(t, incusApi.StatusErrorCheck(err, http.StatusNotFound))
	})
}

func TestNetworkACLSubjects(t *testing.T) {
	t.Parallel()
	skipLocal(t)
	ctx := t.Context()

	t.Run("resolved single and dual-stack subjects", func(t *testing.T) {
		t.Parallel()

		c := newRandomTestClient(t, "net-acl-subj-")

		acl := &incusApi.NetworkACLsPost{
			NetworkACLPost: incusApi.NetworkACLPost{Name: "dns-acl"},
			NetworkACLPut: incusApi.NetworkACLPut{
				Egress: []incusApi.NetworkACLRule{
					{
						Action:          "allow",
						State:           "enabled",
						Destination:     shared.ACLTargetDNS,
						Protocol:        "udp",
						DestinationPort: "53",
					},
					{
						Action:          "allow",
						State:           "enabled",
						Destination:     shared.ACLTargetDNS,
						Protocol:        "tcp",
						DestinationPort: "53",
					},
				},
			},
		}

		res, err := c.Resource(KindNetwork, "acl-net", &NetworkConfig{
			ACL:         acl,
			ACLSubjects: map[string]string{shared.ACLTargetDNS: "10.40.0.53/32"},
		})
		require.NoError(t, err)

		net, ok := res.(*Network)
		require.True(t, ok)
		require.NoError(t, RunAction(ctx, net, ActionEnsure, OptionCreate()))
		require.NoError(t, RunAction(ctx, net, ActionStart))

		conn, err := c.Connection()
		require.NoError(t, err)

		got, _, err := conn.GetNetworkACL(ctx, net.IncusProject(), "dns-acl")
		require.NoError(t, err)
		require.Len(t, got.Egress, 2)
		assert.Equal(t, "10.40.0.53/32", got.Egress[0].Destination)
		assert.Equal(t, "udp", got.Egress[0].Protocol)
		assert.Equal(t, "10.40.0.53/32", got.Egress[1].Destination)
		assert.Equal(t, "tcp", got.Egress[1].Protocol)

		// Update to dual-stack subject and re-run Start; original Config.ACL rules must remain intact.
		net.Config.ACLSubjects[shared.ACLTargetDNS] = "10.40.0.53/32,fd42::53/128"
		require.NoError(t, RunAction(ctx, net, ActionStart))

		got, _, err = conn.GetNetworkACL(ctx, net.IncusProject(), "dns-acl")
		require.NoError(t, err)
		require.Len(t, got.Egress, 2)
		assert.Equal(t, "10.40.0.53/32,fd42::53/128", got.Egress[0].Destination)
		assert.Equal(t, "10.40.0.53/32,fd42::53/128", got.Egress[1].Destination)
	})

	t.Run("unresolved subject omits rule instead of widening to any", func(t *testing.T) {
		t.Parallel()

		c := newRandomTestClient(t, "net-acl-unres-")

		acl := &incusApi.NetworkACLsPost{
			NetworkACLPost: incusApi.NetworkACLPost{Name: "unres-acl"},
			NetworkACLPut: incusApi.NetworkACLPut{
				Egress: []incusApi.NetworkACLRule{
					{
						Action:          "allow",
						State:           "enabled",
						Destination:     shared.ACLTargetDNS,
						Protocol:        "udp",
						DestinationPort: "53",
					},
					{
						Action:          "allow",
						State:           "enabled",
						Destination:     "203.0.113.10/32",
						Protocol:        "tcp",
						DestinationPort: "443",
					},
				},
			},
		}

		res, err := c.Resource(KindNetwork, "acl-net", &NetworkConfig{
			ACL:         acl,
			ACLSubjects: map[string]string{shared.ACLTargetDNS: ""},
		})
		require.NoError(t, err)

		net, ok := res.(*Network)
		require.True(t, ok)
		require.NoError(t, RunAction(ctx, net, ActionEnsure, OptionCreate()))
		require.NoError(t, RunAction(ctx, net, ActionStart))

		conn, err := c.Connection()
		require.NoError(t, err)

		got, _, err := conn.GetNetworkACL(ctx, net.IncusProject(), "unres-acl")
		require.NoError(t, err)
		require.Len(t, got.Egress, 1, "unresolved @ic-dns rule must be omitted, not widened to any")
		assert.Equal(t, "203.0.113.10/32", got.Egress[0].Destination)
		assert.Equal(t, "443", got.Egress[0].DestinationPort)
	})
}
