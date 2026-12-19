package main

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/avast/retry-go/v5"
	incusApi "github.com/lxc/incus/v7/shared/api"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lxc/incus-compose/client"
	"github.com/lxc/incus-compose/iclient"
	"github.com/lxc/incus-compose/internal/testlib"
	"github.com/lxc/incus-compose/project"
	"github.com/lxc/incus-compose/shared"
)

func projectDNSZone(t *testing.T, c *client.Client) string {
	t.Helper()

	config, err := c.Global().ProjectConfig(c.Project())
	require.NoError(t, err)

	return config[shared.DNSZoneKey]
}

func TestE2EDNSUpProjectScopeWithZone(t *testing.T) {
	testlib.SkipE2E(t)

	ctx := t.Context()
	pn := strings.ToLower(t.Name())

	dir := testlib.WriteTempFiles(t, map[string]string{
		"compose.yaml": `name: ` + pn + `
x-incus-compose:
  dns:
    scope: project
    zone: testzone.incus
services:
  web:
    image: docker.io/alpine:edge
    command: sh
`,
	})
	compose := filepath.Join(dir, "compose.yaml")

	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	_, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "up", "--detach", "--no-healthd")
	require.NoError(t, err)

	c := projectClient(ctx, t, pn)

	assert.Equal(t, "testzone.incus", projectDNSZone(t, c))

	dnsName := dnsInstanceName(c.IncusProject(), false)
	exists, err := c.InstanceExists(dnsName)
	require.NoError(t, err)
	assert.True(t, exists, "the project-scoped dns sidecar must exist")

	conn, err := c.Connection()
	require.NoError(t, err)

	inst, _, err := conn.GetInstance(ctx, c.IncusProject(), "web-1", nil)
	require.NoError(t, err)

	assert.NotEmpty(t, inst.Config["oci.dns.nameservers"], "instance must have oci.dns.nameservers set")
	assert.Equal(t, "testzone.incus", inst.Config["oci.dns.search"], "instance must have oci.dns.search set to the zone")

	statusOut, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "dns", "status")
	require.NoError(t, err)
	assert.Contains(t, statusOut, "Status: ready")
	assert.Contains(t, statusOut, "IPv4:")
	assert.Contains(t, statusOut, "IPv6:")
	assert.NotContains(t, statusOut, "Metrics:")

	metricsOut, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "dns", "status", "--metrics")
	require.NoError(t, err)
	assert.Contains(t, metricsOut, "Status: ready")
	assert.Contains(t, metricsOut, "Metrics:")

	jsonOut, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "dns", "status", "--format", "json")
	require.NoError(t, err)
	assert.Contains(t, jsonOut, `"status": "ready"`)
	assert.Contains(t, jsonOut, `"ipv4":`)
	assert.Contains(t, jsonOut, `"ipv6":`)
	assert.NotContains(t, jsonOut, `"metrics":`)

	jsonMetricsOut, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "dns", "status", "--metrics", "--format", "json")
	require.NoError(t, err)
	assert.Contains(t, jsonMetricsOut, `"status": "ready"`)
	assert.Contains(t, jsonMetricsOut, `"metrics":`)
}

func TestE2EDNSUpNoDNSFlag(t *testing.T) {
	testlib.SkipE2E(t)

	ctx := t.Context()
	pn := strings.ToLower(t.Name())

	dir := testlib.WriteTempFiles(t, map[string]string{
		"compose.yaml": `name: ` + pn + `
x-incus-compose:
  dns:
    scope: project
    zone: testzone.incus
services:
  web:
    image: docker.io/alpine:edge
    command: sh
`,
	})
	compose := filepath.Join(dir, "compose.yaml")

	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	_, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "up", "--detach", "--no-healthd", "--no-dns")
	require.NoError(t, err)

	c := projectClient(ctx, t, pn)

	dnsName := dnsInstanceName(c.IncusProject(), false)
	exists, err := c.InstanceExists(dnsName)
	require.NoError(t, err)
	assert.False(t, exists, "dns daemon must not exist when --no-dns is passed")

	conn, err := c.Connection()
	require.NoError(t, err)

	inst, _, err := conn.GetInstance(ctx, c.IncusProject(), "web-1", nil)
	require.NoError(t, err)

	assert.Empty(t, projectDNSZone(t, c), "project dns zone must not be set when DNS is disabled")
	assert.Empty(t, inst.Config["oci.dns.nameservers"], "instance must not have nameservers set when DNS is disabled")
	assert.Empty(t, inst.Config["oci.dns.search"], "instance must not have search domain set when DNS is disabled")
}

// TestE2EDNSUpRecreateNoDNS pins that `up --recreate --no-dns` takes DNS down
// with the networks it deletes. Honoring --no-dns in that down would leave
// the project-scoped sidecar on a network the recreate then cannot delete.
func TestE2EDNSUpRecreateNoDNS(t *testing.T) {
	testlib.SkipE2E(t)

	ctx := t.Context()
	pn := strings.ToLower(t.Name())

	dir := testlib.WriteTempFiles(t, map[string]string{
		"compose.yaml": `name: ` + pn + `
x-incus-compose:
  dns:
    scope: project
services:
  web:
    image: docker.io/alpine:edge
    command: sh
`,
	})
	compose := filepath.Join(dir, "compose.yaml")

	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	_, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "up", "--detach", "--no-healthd")
	require.NoError(t, err)

	_, err = testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "up", "--detach", "--no-healthd", "--recreate", "--no-dns")
	require.NoError(t, err)

	c := projectClient(ctx, t, pn)

	exists, err := c.InstanceExists(dnsInstanceName(c.IncusProject(), false))
	require.NoError(t, err)
	assert.False(t, exists, "up --recreate --no-dns kept the dns sidecar on the recreated network")
}

func TestE2EDNSUpDisabledInCompose(t *testing.T) {
	testlib.SkipE2E(t)

	ctx := t.Context()
	pn := strings.ToLower(t.Name())

	dir := testlib.WriteTempFiles(t, map[string]string{
		"compose.yaml": `name: ` + pn + `
x-incus-compose:
  dns:
    disabled: true
    scope: project
    zone: testzone.incus
services:
  web:
    image: docker.io/alpine:edge
    command: sh
`,
	})
	compose := filepath.Join(dir, "compose.yaml")

	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	_, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "up", "--detach", "--no-healthd")
	require.NoError(t, err)

	// The down a recreate runs reads DNS.Disabled rather than a NoDNS of its
	// own; with DNS off in the file there is no sidecar or wiring to find.
	_, err = testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "up", "--detach", "--no-healthd", "--recreate")
	require.NoError(t, err)

	c := projectClient(ctx, t, pn)

	dnsName := dnsInstanceName(c.IncusProject(), false)
	exists, err := c.InstanceExists(dnsName)
	require.NoError(t, err)
	assert.False(t, exists, "dns daemon must not exist when x-incus-compose.dns.disabled is true")

	conn, err := c.Connection()
	require.NoError(t, err)

	inst, _, err := conn.GetInstance(ctx, c.IncusProject(), "web-1", nil)
	require.NoError(t, err)

	assert.Empty(t, projectDNSZone(t, c), "project dns zone must not be set when DNS is disabled")
	assert.Empty(t, inst.Config["oci.dns.nameservers"], "instance must not have nameservers set when DNS is disabled")
	assert.Empty(t, inst.Config["oci.dns.search"], "instance must not have search domain set when DNS is disabled")
}

func TestE2EDNSUpDefaultZone(t *testing.T) {
	testlib.SkipE2E(t)

	ctx := t.Context()
	pn := strings.ToLower(t.Name())

	dir := testlib.WriteTempFiles(t, map[string]string{
		"compose.yaml": `name: ` + pn + `
x-incus-compose:
  dns:
    scope: project
services:
  web:
    image: docker.io/alpine:edge
    command: sh
`,
	})
	compose := filepath.Join(dir, "compose.yaml")

	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	_, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "up", "--detach", "--no-healthd")
	require.NoError(t, err)

	c := projectClient(ctx, t, pn)

	assert.Equal(t, pn+"."+project.DefaultDNSZoneSuffix, projectDNSZone(t, c))

	dnsName := dnsInstanceName(c.IncusProject(), false)
	exists, err := c.InstanceExists(dnsName)
	require.NoError(t, err)
	assert.True(t, exists, "the project-scoped dns sidecar must exist")

	conn, err := c.Connection()
	require.NoError(t, err)

	inst, _, err := conn.GetInstance(ctx, c.IncusProject(), "web-1", nil)
	require.NoError(t, err)

	assert.NotEmpty(t, inst.Config["oci.dns.nameservers"], "instance must have oci.dns.nameservers set")
	assert.Equal(t, pn+"."+project.DefaultDNSZoneSuffix, inst.Config["oci.dns.search"], "instance must have oci.dns.search set to default zone")
}

// TestE2EDNSPerServiceDNSOverride is the #298 reproducer: a service that adds
// dns: after its first up must get it on the recreate, and removing it again
// must revert to the ic-dns default. Without the InstanceDefaults split the
// recreate kept the ic-dns IP over the service's own dns:.
func TestE2EDNSPerServiceDNSOverride(t *testing.T) {
	testlib.SkipE2E(t)

	ctx := t.Context()
	pn := strings.ToLower(t.Name())

	composeNoDNS := `name: ` + pn + `
x-incus-compose:
  dns:
    scope: project
services:
  web:
    image: docker.io/alpine:edge
    x-incus:
      oci.entrypoint: sh
`
	composeWithDNS := `name: ` + pn + `
x-incus-compose:
  dns:
    scope: project
services:
  web:
    image: docker.io/alpine:edge
    x-incus:
      oci.entrypoint: sh
    dns: [9.9.9.9]
`

	dir := testlib.WriteTempFiles(t, map[string]string{"compose.yaml": composeNoDNS})
	compose := filepath.Join(dir, "compose.yaml")

	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	_, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "up", "--detach", "--no-healthd")
	require.NoError(t, err)

	c := projectClient(ctx, t, pn)
	conn, err := c.Connection()
	require.NoError(t, err)

	inst, _, err := conn.GetInstance(ctx, c.IncusProject(), "web-1", nil)
	require.NoError(t, err)

	dnsIP := inst.Config["oci.dns.nameservers"]
	require.NotEmpty(t, dnsIP, "instance must get the ic-dns nameserver by default")
	require.Equal(t, pn+"."+project.DefaultDNSZoneSuffix, inst.Config["oci.dns.search"])
	createdAt := inst.CreatedAt

	// Adding dns: changes the config hash, so up recreates the instance.
	require.NoError(t, os.WriteFile(compose, []byte(composeWithDNS), 0o600))
	_, err = testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "up", "--detach", "--no-healthd")
	require.NoError(t, err)

	inst, _, err = conn.GetInstance(ctx, c.IncusProject(), "web-1", nil)
	require.NoError(t, err)

	assert.True(t, inst.CreatedAt.After(createdAt), "adding dns: must recreate the instance")
	assert.Equal(t, "9.9.9.9", inst.Config["oci.dns.nameservers"], "service dns: must win over the ic-dns default on recreate")
	assert.Empty(t, inst.Config["oci.dns.search"], "dns: without dns_search: suppresses the default search domain")

	// Removing dns: again recreates and reverts to the project default.
	require.NoError(t, os.WriteFile(compose, []byte(composeNoDNS), 0o600))
	_, err = testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "up", "--detach", "--no-healthd")
	require.NoError(t, err)

	inst, _, err = conn.GetInstance(ctx, c.IncusProject(), "web-1", nil)
	require.NoError(t, err)

	assert.Equal(t, dnsIP, inst.Config["oci.dns.nameservers"], "removing dns: must revert to the ic-dns default")
	assert.Equal(t, pn+"."+project.DefaultDNSZoneSuffix, inst.Config["oci.dns.search"])
}

func TestE2EDNSPerServiceDNSOverrideScale(t *testing.T) {
	testlib.SkipE2E(t)

	ctx := t.Context()
	pn := strings.ToLower(t.Name())

	dir := testlib.WriteTempFiles(t, map[string]string{
		"compose.yaml": `name: ` + pn + `
x-incus-compose:
  dns:
    scope: project
services:
  web:
    image: docker.io/alpine:edge
    x-incus:
      oci.entrypoint: sh
    dns: [9.9.9.9]
`,
	})
	compose := filepath.Join(dir, "compose.yaml")

	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	_, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "up", "--detach", "--no-healthd", "--scale", "web=2")
	require.NoError(t, err)

	c := projectClient(ctx, t, pn)
	conn, err := c.Connection()
	require.NoError(t, err)

	for _, name := range []string{"web-1", "web-2"} {
		inst, _, err := conn.GetInstance(ctx, c.IncusProject(), name, nil)
		require.NoError(t, err)
		assert.Equal(t, "9.9.9.9", inst.Config["oci.dns.nameservers"], "replica %s must keep the service dns:", name)
		assert.Empty(t, inst.Config["oci.dns.search"], "replica %s must not get the default search domain", name)
	}
}

func TestE2EDNSExternalOVNNetwork(t *testing.T) {
	testlib.SkipE2E(t)

	ctx := t.Context()

	gc, err := client.NewTestClient(ctx)
	require.NoError(t, err)
	require.NoError(t, gc.Connect())

	ovn, err := gc.DetectOVN()
	require.NoError(t, err)

	if !ovn {
		t.Skip("no OVN on this server")
	}

	pn := "dns-ext-ovn-" + strings.ToLower(shared.RandString(8))

	c, err := gc.EnsureProject(pn, client.EnsureProjectWithCreate(), client.EnsureProjectWithNetworkDriver("ovn"))
	require.NoError(t, err)
	require.NoError(t, c.Open())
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

	dir := testlib.WriteTempFiles(t, map[string]string{
		"compose.yaml": `name: ` + pn + `
services:
  onext:
    image: docker.io/alpine:edge
    x-incus:
      oci.entrypoint: sh
    networks:
      - ext
  ondefault:
    image: docker.io/alpine:edge
    x-incus:
      oci.entrypoint: sh
networks:
  ext:
    external: true
    name: ext
`,
	})
	compose := filepath.Join(dir, "compose.yaml")

	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	_, err = testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "up", "--detach", "--no-healthd")
	require.NoError(t, err)

	peerName := client.SanitizeIncusName(fmt.Sprintf("%s-ext-dns", c.IncusProject()), -1)

	resolverPeer, _, err := conn.GetNetworkPeer(ctx, defaultGlobalProject, defaultGlobalNetwork, peerName)
	require.NoError(t, err)
	assert.Equal(t, incusApi.NetworkStatusCreated, resolverPeer.Status, "icompose0 peer must be Created, not Pending")

	extPeer, _, err := conn.GetNetworkPeer(ctx, c.IncusProject(), "ext", peerName)
	require.NoError(t, err)
	assert.Equal(t, incusApi.NetworkStatusCreated, extPeer.Status, "external OVN network peer must be Created")

	incusExt, _, err := conn.GetNetwork(ctx, c.IncusProject(), "ext")
	require.NoError(t, err)
	assert.Empty(t, incusExt.Config["security.acls"], "external OVN network must not have security.acls added")

	// The sidecar reports /ready once its first sweep is published, but the
	// instances created by this up reach it only through later events, and on
	// a loaded runner that takes longer than a fixed handful of retries.
	retryCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()

	err = retry.New(
		retry.Context(retryCtx),
		retry.Attempts(0),
		retry.Delay(time.Second),
		retry.DelayType(retry.FixedDelay),
		retry.LastErrorOnly(true),
	).Do(func() error {
		stdout := &bytes.Buffer{}
		stderr := &bytes.Buffer{}
		updates, execErr := conn.ExecInstance(ctx, c.IncusProject(), "onext-1", incusApi.InstanceExecPost{
			Command: []string{"nslookup", "onext"},
		}, &iclient.InstanceExecArgs{Stdout: stdout, Stderr: stderr})
		if execErr != nil {
			return execErr
		}

		op, waitErr := iclient.WaitOperation(ctx, updates)
		if waitErr != nil {
			return waitErr
		}

		code, ok := op.Metadata["return"].(float64)
		if !ok || int(code) != 0 {
			return fmt.Errorf("nslookup failed (exit %v): stdout=%q, stderr=%q", op.Metadata["return"], stdout.String(), stderr.String())
		}

		return nil
	})
	require.NoError(t, err, "container on external OVN network must resolve project services via ic-dns")

	_, err = testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "down")
	require.NoError(t, err)

	_, _, err = conn.GetNetworkPeer(ctx, defaultGlobalProject, defaultGlobalNetwork, peerName)
	require.Error(t, err)
	assert.True(t, incusApi.StatusErrorCheck(err, http.StatusNotFound), "icompose0 peer must be removed on down")

	_, _, err = conn.GetNetworkPeer(ctx, c.IncusProject(), "ext", peerName)
	require.Error(t, err)
	assert.True(t, incusApi.StatusErrorCheck(err, http.StatusNotFound), "external OVN network peer must be removed on down")

	_, _, err = conn.GetNetwork(ctx, c.IncusProject(), "ext")
	require.NoError(t, err, "external OVN network itself must still exist after down")
}
