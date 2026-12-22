package main

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/url"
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
	"github.com/lxc/incus-compose/shared"
)

func cleanLines(t *testing.T, in string) []string {
	var out []string
	for _, line := range strings.Split(strings.TrimSpace(in), "\n") {
		if s := strings.TrimSpace(line); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// TestE2EUpNoDeps verifies `up <service> --no-deps` starts only the named service
// and does not wait on its (unstarted) service_healthy dependencies.
func TestE2EUpNoDeps(t *testing.T) {
	t.Parallel()
	testlib.SkipE2E(t)

	compose := testlib.Fixture(t, "proxy", "compose.yaml")

	ctx := t.Context()
	pn := t.Name()

	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	_, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "up", "--detach", "--no-healthd", "--no-deps", "frontend")
	require.NoError(t, err)

	_, err = testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "ps", "--quiet")
	require.NoError(t, err)

	c := projectClient(ctx, t, pn)
	exists, err := c.InstanceExists("frontend-1")
	require.NoError(t, err)
	assert.True(t, exists)

	exists, err = c.InstanceExists("backend1-1")
	require.NoError(t, err)
	assert.False(t, exists)

	exists, err = c.InstanceExists("backend2-1")
	require.NoError(t, err)
	assert.False(t, exists)
}

// TestE2EConfigOverwritesImageFile verifies a config whose target already exists
// in the image replaces it. The busybox image ships /etc/nsswitch.conf, so the
// marker content can only come from the pushed config.
func TestE2EConfigOverwritesImageFile(t *testing.T) {
	t.Parallel()
	testlib.SkipE2E(t)

	compose := testlib.Fixture(t, "with-configs", "compose.yaml")

	ctx := t.Context()
	pn := t.Name()

	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	_, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "up", "--detach")
	require.NoError(t, err)

	stdout, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "exec", "--no-tty", "app",
		"--", "cat", "/etc/nsswitch.conf")
	require.NoError(t, err)
	assert.Contains(t, stdout, "overwrote-the-image-file",
		"the pushed config must replace the image's own file")
}

// TestE2EEntrypointReplacesImageEntrypoint verifies compose `entrypoint:` sets
// oci.entrypoint outright. The contract is an absence: the image's own
// entrypoint must not be prefixed, which is the only thing distinguishing a
// replace from the append that `command:` alone still does.
func TestE2EEntrypointReplacesImageEntrypoint(t *testing.T) {
	t.Parallel()
	testlib.SkipE2E(t)

	compose := testlib.Fixture(t, "proxy", "compose.yaml")

	ctx := t.Context()
	pn := t.Name()

	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	_, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "up", "--detach",
		"--no-start", "--no-healthd", "--no-deps", "backend1")
	require.NoError(t, err)

	c := projectClient(ctx, t, pn)
	conn, err := c.Connection()
	require.NoError(t, err)

	inst, _, err := conn.GetInstance(ctx, c.IncusProject(), "backend1-1", nil)
	require.NoError(t, err)

	// The busybox entrypoint is "sh"; an append would prefix it here. The shell
	// script also has to survive as a single argument.
	assert.Equal(t,
		`/bin/sh -c 'mkdir -p /www && echo backend1-ok > /www/index.html && httpd -f -v -p 8080 -h /www'`,
		inst.Config["oci.entrypoint"])
}

// TestE2EUpDeps verifies `up <service>` (default) follows depends_on and starts the
// linked services too.
func TestE2EUpDeps(t *testing.T) {
	t.Parallel()
	testlib.SkipE2E(t)

	compose := testlib.Fixture(t, "proxy", "compose.yaml")

	ctx := t.Context()
	pn := t.Name()

	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	_, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "up", "--detach", "frontend")
	require.NoError(t, err)

	c := projectClient(ctx, t, pn)
	exists, err := c.InstanceExists("frontend-1")
	require.NoError(t, err)
	assert.True(t, exists)

	exists, err = c.InstanceExists("backend1-1")
	require.NoError(t, err)
	assert.True(t, exists)

	exists, err = c.InstanceExists("backend2-1")
	require.NoError(t, err)
	assert.True(t, exists)
}

// TestE2EDownNoDeps verifies `down <service> --no-deps` removes only the named
// service and leaves its dependants running.
func TestE2EDownNoDeps(t *testing.T) {
	t.Parallel()
	testlib.SkipE2E(t)

	compose := testlib.Fixture(t, "proxy", "compose.yaml")

	ctx := t.Context()
	pn := t.Name()

	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	_, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "up", "--detach")
	require.NoError(t, err)

	_, err = testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "down", "--no-deps", "backend1")
	require.NoError(t, err)

	c := projectClient(ctx, t, pn)
	exists, err := c.InstanceExists("frontend-1")
	require.NoError(t, err)
	assert.True(t, exists)

	exists, err = c.InstanceExists("backend2-1")
	require.NoError(t, err)
	assert.True(t, exists)

	exists, err = c.InstanceExists("backend1-1")
	require.NoError(t, err)
	assert.False(t, exists)
}

// TestE2EDownDeps verifies `down <service>` (default) follows depends_on in reverse
// and also removes the services that depend on the named one.
func TestE2EDownDeps(t *testing.T) {
	t.Parallel()
	testlib.SkipE2E(t)

	compose := testlib.Fixture(t, "proxy", "compose.yaml")

	ctx := t.Context()
	pn := t.Name()

	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	_, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "up", "--detach")
	require.NoError(t, err)

	c := projectClient(ctx, t, pn)
	exists, err := c.InstanceExists("frontend-1")
	require.NoError(t, err)
	assert.True(t, exists)

	_, err = testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "down", "backend1")
	require.NoError(t, err)

	exists, err = c.InstanceExists("backend2-1")
	require.NoError(t, err)
	assert.True(t, exists)

	exists, err = c.InstanceExists("backend1-1")
	require.NoError(t, err)
	assert.False(t, exists)
}

// TestE2EPsDeps verifies that `ps <service> --with-deps` includes the linked
// services as real services, whereas the default scopes to the named service
// (other running instances show up only as <orphan>).
func TestE2EPsDeps(t *testing.T) {
	t.Parallel()
	testlib.SkipE2E(t)

	compose := testlib.Fixture(t, "proxy", "compose.yaml")

	ctx := t.Context()
	pn := t.Name()

	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	_, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "up", "--detach")
	require.NoError(t, err)

	stdoutNoDeps, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "ps", "--services", "frontend")
	require.NoError(t, err)

	noDeps := cleanLines(t, stdoutNoDeps)
	require.Contains(t, noDeps, "frontend")
	require.NotContains(t, noDeps, "backend1")
	require.NotContains(t, noDeps, "backend2")

	stdoutDeps, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "ps", "--services", "--with-deps", "frontend")
	require.NoError(t, err)

	withDeps := cleanLines(t, stdoutDeps)
	require.Contains(t, withDeps, "frontend")
	require.Contains(t, withDeps, "backend1")
	require.Contains(t, withDeps, "backend2")
}

// TestE2EStartStopRestartWithDeps exercises start/stop/restart/logs with and
// without --with-deps. The default keeps each command scoped to the named
// service (and, crucially, start does not block on out-of-scope healthd
// dependency conditions); --with-deps follows depends_on like up/down.
func TestE2EStartStopRestartWithDeps(t *testing.T) {
	t.Parallel()
	testlib.SkipE2E(t)

	compose := testlib.Fixture(t, "three-services", "compose.yaml")

	ctx := t.Context()
	pn := t.Name()

	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	tests := []e2eTest{
		{
			name:            "up",
			args:            []string{"-f", compose, "up", "--detach"},
			snapshotList:    true,
			snapStripHealth: false,
		},
		{
			name:            "restart",
			args:            []string{"-f", compose, "restart", "--with-deps", "frontend"},
			snapshotList:    true,
			snapStripHealth: false,
		},
		{
			name:            "stop manually",
			args:            []string{"-f", compose, "stop", "frontend", "backend1", "backend2"},
			snapshotList:    true,
			snapStripHealth: false,
		},
		{
			name:            "start deps",
			args:            []string{"-f", compose, "start", "--with-deps", "frontend"},
			snapshotList:    true,
			snapStripHealth: false,
		},
		{
			name:            "stop deps",
			args:            []string{"-f", compose, "stop", "--with-deps", "backend1"},
			snapshotList:    true,
			snapStripHealth: false,
		},
	}

	runE2ETests(ctx, t, pn, tests)
}

func TestE2EUpUp(t *testing.T) {
	t.Parallel()
	testlib.SkipE2E(t)

	ctx := t.Context()
	pn := t.Name()
	compose := testlib.Fixture(t, "simple", "compose.yaml")

	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	tests := []e2eTest{
		{
			name: "up",
			args: []string{"-f", compose, "up", "--detach"},
		},
		{
			name: "up2",
			args: []string{"-f", compose, "up", "--detach"},
		},
	}

	runE2ETests(ctx, t, pn, tests)
}

func TestE2EDownDown(t *testing.T) {
	t.Parallel()
	testlib.SkipE2E(t)

	ctx := t.Context()
	pn := t.Name()
	compose := testlib.Fixture(t, "simple", "compose.yaml")

	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	tests := []e2eTest{
		{
			name: "up",
			args: []string{"-f", compose, "up", "--detach"},
		},
		{
			name: "down1",
			args: []string{"-f", compose, "down"},
		},
		{
			name: "down2",
			args: []string{"-f", compose, "down"},
		},
	}

	runE2ETests(ctx, t, pn, tests)
}

func TestE2EDownProjectDeletesNetworks(t *testing.T) {
	t.Parallel()
	testlib.SkipE2E(t)

	ctx := t.Context()
	pn := t.Name()
	compose := testlib.Fixture(t, "simple", "compose.yaml")

	networks := plannedNetworkNames(ctx, t, pn, compose)
	require.NotEmpty(t, networks)

	cleaned := false
	t.Cleanup(func() {
		if cleaned {
			return
		}

		_, err := testlib.RunCompose(context.Background(), t, pn, "", nil, "-f", compose, "down", "--project")
		if err != nil {
			t.Errorf("cleaning up project %s: %v", pn, err)
		}
	})

	_, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "up", "--detach")
	require.NoError(t, err)

	c := projectClient(ctx, t, pn)

	// An isolated project owns its networks; otherwise they live in default.
	netProject := incusApi.ProjectDefaultName
	if c.FeaturesNetworks() {
		netProject = c.IncusProject()
	}

	for _, name := range networks {
		conn, err := c.Connection()
		require.NoError(t, err)
		_, _, err = conn.GetNetwork(ctx, netProject, name)
		require.NoError(t, err, "for network %q", name)
	}

	_, err = testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "down", "--project")
	require.NoError(t, err)
	cleaned = true

	for _, name := range networks {
		conn, err := c.Connection()
		require.NoError(t, err)
		_, _, err = conn.GetNetwork(ctx, netProject, name)
		require.Error(t, err, "for network %q", name)
	}
}

func TestE2EUpRecreate(t *testing.T) {
	t.Parallel()
	testlib.SkipE2E(t)

	ctx := t.Context()
	pn := t.Name()
	compose := testlib.Fixture(t, "simple", "compose.yaml")

	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	tests := []e2eTest{
		{
			name: "up simple",
			args: []string{"-f", compose, "up", "--detach", "--recreate"},
		},
		{
			name: "list simple",
			args: []string{"-f", compose, "list"},
		},
	}

	runE2ETests(ctx, t, pn, tests)
}

func TestE2EUpUpRecreate(t *testing.T) {
	t.Parallel()
	testlib.SkipE2E(t)

	ctx := t.Context()
	pn := t.Name()
	compose := testlib.Fixture(t, "simple", "compose.yaml")

	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	tests := []e2eTest{
		{
			name: "up simple",
			args: []string{"-f", compose, "up", "--detach"},
		},
		{
			name: "list1 simple",
			args: []string{"-f", compose, "list"},
		},
		{
			name: "up simple",
			args: []string{"-f", compose, "up", "--detach", "--recreate"},
		},
		{
			name: "list2 simple",
			args: []string{"-f", compose, "list"},
		},
	}

	runE2ETests(ctx, t, pn, tests)
}

func TestE2EUpRecreateDown(t *testing.T) {
	t.Parallel()
	testlib.SkipE2E(t)

	ctx := t.Context()
	pn := t.Name()
	compose := testlib.Fixture(t, "simple", "compose.yaml")

	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	tests := []e2eTest{
		{
			name: "up simple",
			args: []string{"-f", compose, "up", "--detach"},
		},
		{
			name: "list simple",
			args: []string{"-f", compose, "list"},
		},
		{
			name: "recreate simple",
			args: []string{"-f", compose, "up", "--detach", "--recreate"},
		},
		{
			name: "list recreated simple",
			args: []string{"-f", compose, "list"},
		},
	}

	runE2ETests(ctx, t, pn, tests)
}

func TestE2ELifecycleSimple(t *testing.T) {
	t.Parallel()
	testlib.SkipE2E(t)

	ctx := t.Context()
	pn := t.Name()
	compose := testlib.Fixture(t, "simple", "compose.yaml")

	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	tests := []e2eTest{
		{
			name: "up",
			args: []string{"-f", compose, "up", "--detach"},
		},
		{
			name:     "ps json",
			args:     []string{"-f", compose, "ps", "--format", "json", "--all"},
			snapshot: true,
		},
		{
			name:     "ps quiet",
			args:     []string{"-f", compose, "ps", "--format", "json", "--all", "--quiet"},
			snapshot: true,
		},
		{
			name:     "ps services",
			args:     []string{"-f", compose, "ps", "--format", "json", "--all", "--services"},
			snapshot: true,
		},
		{
			name: "stop service",
			args: []string{"-f", compose, "stop", "web"},
		},
		{
			name:     "ps stopped",
			args:     []string{"-f", compose, "ps", "--format", "json", "--all"},
			snapshot: true,
		},
		{
			name: "start service",
			args: []string{"-f", compose, "start", "web"},
		},
		{
			name: "exec",
			args: []string{"-f", compose, "exec", "web", "echo", "hello"},
		},
		{
			name: "restart service",
			args: []string{"-f", compose, "restart", "web"},
		},
		{
			name: "down resources",
			args: []string{"-f", compose, "down"},
		},
	}

	runE2ETests(ctx, t, pn, tests)
}

func TestE2EUpDownScale(t *testing.T) {
	t.Parallel()
	testlib.SkipE2E(t)

	ctx := t.Context()
	pn := t.Name()
	compose := testlib.Fixture(t, "scale", "compose.yaml")

	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	tests := []e2eTest{
		{
			name: "up",
			args: []string{"-f", compose, "up", "--detach"},
		},
		{
			name: "scale",
			args: []string{"-f", compose, "up", "--detach", "--scale=web=3"},
		},
	}

	runE2ETests(ctx, t, pn, tests)
}

func TestE2EUpDownDownscale(t *testing.T) {
	t.Parallel()
	testlib.SkipE2E(t)

	ctx := t.Context()
	pn := t.Name()
	compose := testlib.Fixture(t, "scale", "compose.yaml")

	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	tests := []e2eTest{
		{
			name: "up",
			args: []string{"-f", compose, "up", "--detach"},
		},
		{
			name: "downscale",
			args: []string{"-f", compose, "up", "--detach", "--scale=web=6"},
		},
	}

	runE2ETests(ctx, t, pn, tests)
}

func TestE2EUpDownWithScale(t *testing.T) {
	t.Parallel()
	testlib.SkipE2E(t)
	testlib.SkipLocalStorageCluster(t)

	ctx := t.Context()
	pn := t.Name()
	compose := testlib.Fixture(t, "scale", "compose.yaml")

	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	tests := []e2eTest{
		{
			name: "up",
			args: []string{"-f", compose, "up", "--detach"},
		},
		{
			name: "list",
			args: []string{"-f", compose, "list"},
		},
	}

	runE2ETests(ctx, t, pn, tests)
}

func TestE2EListSnapshots(t *testing.T) {
	t.Parallel()
	testlib.SkipE2E(t)

	ctx := t.Context()
	pn := t.Name()
	compose := testlib.Fixture(t, "simple", "compose.yaml")

	_, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "up", "--detach")
	require.NoError(t, err)

	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	tests := []e2eTest{
		{
			name: "list_yaml",
			args: []string{"-f", compose, "list", "--format", "yaml"},
		},
		{
			name: "list_json",
			args: []string{"-f", compose, "list", "--format", "json"},
		},
	}

	runE2ETests(ctx, t, pn, tests)
}

func TestE2EExternalNetwork(t *testing.T) {
	t.Parallel()
	testlib.SkipE2E(t)

	ctx := t.Context()
	pn := t.Name()
	compose := testlib.Fixture(t, "test-external-network", "compose.yaml")

	gc, err := client.NewTestClient(ctx)
	require.NoError(t, err)

	conn, err := gc.Connection()
	require.NoError(t, err)

	_, _, err = conn.GetNetwork(ctx, incusApi.ProjectDefaultName, "incusbr0")
	if err != nil {
		t.Skipf("No incusbr0: %v", err)
	}

	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	tests := []e2eTest{
		{
			name: "up test-external-network",
			args: []string{"-f", compose, "up", "--detach"},
		},
		{
			name: "list test-external-network",
			args: []string{"-f", compose, "list"},
		},
	}

	runE2ETests(ctx, t, pn, tests)
}

func TestE2EUpDownWithIncusOptions(t *testing.T) {
	t.Parallel()
	testlib.SkipE2E(t)

	ctx := t.Context()
	pn := t.Name()
	compose := testlib.Fixture(t, "with-incus-options", "compose.yaml")

	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	tests := []e2eTest{
		{
			name: "up with-incus-options",
			args: []string{"-f", compose, "up", "--detach"},
		},
		{
			name: "list with-incus-options",
			args: []string{"-f", compose, "list"},
		},
	}

	runE2ETests(ctx, t, pn, tests)
}

func TestE2EUpDownWithProjectOptions(t *testing.T) {
	t.Parallel()
	testlib.SkipE2E(t)
	testlib.SkipLocalStorageCluster(t)

	ctx := t.Context()
	// A name of its own per run: ic-healthd keeps a project's config from its
	// first read until a sweep, across a delete, so a project recreated under a
	// name it saw unmarked stays unwatched.
	pn := t.Name() + "-" + strings.ToLower(shared.RandString(6))
	compose := testlib.Fixture(t, "with-project-options", "compose.yaml")

	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	// The fixture sets healthd.external, so up leaves healthd to someone else
	// and waits for it to mark the restarting services healthy. Here the test
	// is that someone.
	tests := []e2eTest{
		{
			name: "healthd up with-project-options",
			args: []string{"-f", compose, "healthd", "up"},
		},
		{
			name: "up with-project-options",
			args: []string{"-f", compose, "up", "--detach"},
		},
		{
			name: "list with-project-options",
			args: []string{"-f", compose, "list"},
		},
	}

	runE2ETests(ctx, t, pn, tests)
}

func TestE2EUpDownWithSecrets(t *testing.T) {
	t.Parallel()
	testlib.SkipE2E(t)

	ctx := t.Context()
	pn := t.Name()
	compose := testlib.Fixture(t, "with-secrets", "compose.yaml")

	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	tests := []e2eTest{
		{
			name: "up with-secrets",
			args: []string{"-f", compose, "up", "--detach"},
		},
		{
			name: "list with-secrets",
			args: []string{"-f", compose, "list"},
		},
	}

	runE2ETests(ctx, t, pn, tests)
}

func TestE2EUpDownWithSecretsVerifyFiles(t *testing.T) {
	t.Parallel()
	testlib.SkipE2E(t)

	ctx := t.Context()
	pn := t.Name()
	compose := testlib.Fixture(t, "with-secrets", "compose.yaml")

	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	_, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "up", "--detach")
	require.NoError(t, err)

	// Verify each secret file exists with correct perms/ownership
	checks := []struct {
		path  string
		perms string
		uid   string
		gid   string
	}{
		{"/run/secrets/demo_secret", "-r--------", "0", "0"},   // default mode 0o600
		{"/run/secrets/db_password", "-r--------", "0", "0"},   // default mode 0o600
		{"/app/secrets/api.key", "-r--r--r--", "1000", "1000"}, // explicit 0o444 + uid/gid
	}

	for _, tc := range checks {
		stdout, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "exec", "--no-tty", "app",
			"--", "ls", "-ln", tc.path)
		require.NoError(t, err)

		fields := strings.Fields(stdout)
		require.GreaterOrEqual(t, len(fields), 4, "unexpected ls output for %s: %q", tc.path, stdout)
		assert.Equal(t, tc.perms, fields[0], "perms for %s", tc.path)
		assert.Equal(t, tc.uid, fields[2], "uid for %s", tc.path)
		assert.Equal(t, tc.gid, fields[3], "gid for %s", tc.path)
	}
}

func TestE2EUpDownWithConfigs(t *testing.T) {
	t.Parallel()
	testlib.SkipE2E(t)

	ctx := t.Context()
	pn := t.Name()
	compose := testlib.Fixture(t, "with-configs", "compose.yaml")

	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	tests := []e2eTest{
		{
			name: "up with-configs",
			args: []string{"-f", compose, "up", "--detach"},
		},
		{
			name: "list with-configs",
			args: []string{"-f", compose, "list"},
		},
	}

	runE2ETests(ctx, t, pn, tests)
}

func TestE2EUpDownWithConfigsVerifyFiles(t *testing.T) {
	t.Parallel()
	testlib.SkipE2E(t)

	ctx := t.Context()
	pn := t.Name()
	compose := testlib.Fixture(t, "with-configs", "compose.yaml")

	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	_, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "up", "--detach")
	require.NoError(t, err)

	// Verify each config file exists with correct perms/ownership
	checks := []struct {
		path  string
		perms string
		uid   string
		gid   string
	}{
		{"/app_config", "-r--r--r--", "0", "0"},               // default mode 0o444
		{"/db_config", "-r--r--r--", "0", "0"},                // default mode 0o444
		{"/etc/nginx/nginx.conf", "-r--r-----", "101", "101"}, // explicit 0o640, write bit ignored -> 0o440
	}

	for _, tc := range checks {
		stdout, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "exec", "--no-tty", "app",
			"--", "ls", "-ln", tc.path)
		require.NoError(t, err)

		fields := strings.Fields(stdout)
		require.GreaterOrEqual(t, len(fields), 4, "unexpected ls output for %s: %q", tc.path, stdout)
		assert.Equal(t, tc.perms, fields[0], "perms for %s", tc.path)
		assert.Equal(t, tc.uid, fields[2], "uid for %s", tc.path)
		assert.Equal(t, tc.gid, fields[3], "gid for %s", tc.path)
	}
}

func TestE2EDownImages(t *testing.T) {
	t.Parallel()
	testlib.SkipE2E(t)

	ctx := t.Context()
	pn := t.Name()
	compose := testlib.Fixture(t, "simple", "compose.yaml")

	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	_, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "up", "--detach")
	require.NoError(t, err)

	_, err = testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "down")
	require.NoError(t, err)

	c := projectClient(ctx, t, pn)
	r, err := c.Resource(client.KindImage, "docker.io/alpine:edge", &client.ImageConfig{})
	require.NoError(t, err)
	require.NoError(t, client.RunAction(ctx, r, client.ActionEnsure), "image should survive plain down")

	_, err = testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "up", "--detach")
	require.NoError(t, err)

	_, err = testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "down", "--images")
	require.NoError(t, err)

	r, err = c.Resource(client.KindImage, "docker.io/nginx:alpine", &client.ImageConfig{})
	require.NoError(t, err)
	require.Error(t, client.RunAction(ctx, r, client.ActionEnsure), "image should be removed by down --images")
}

// TestE2EDownImagesRemovesInstanceImage verifies down --images also removes
// the image an instance ran once the compose file has moved to another tag:
// no compose-file resource names the old image anymore, only the instance's
// user.image_alias does.
func TestE2EDownImagesRemovesInstanceImage(t *testing.T) {
	t.Parallel()
	testlib.SkipE2E(t)

	ctx := t.Context()
	pn := t.Name()

	dir := testlib.WriteTempFiles(t, map[string]string{
		"compose.yaml": `services:
  web:
    image: docker.io/library/busybox:1.36-glibc
    x-incus:
      oci.entrypoint: sh
`,
	})
	compose := filepath.Join(dir, "compose.yaml")

	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	_, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "up", "--detach")
	require.NoError(t, err)

	// The compose file moves on while the instance keeps running the old
	// tag; no up in between, so nothing recreates it.
	err = os.WriteFile(compose, []byte(`services:
  web:
    image: docker.io/library/busybox:1.37-glibc
    x-incus:
      oci.entrypoint: sh
`), 0o644)
	require.NoError(t, err)

	_, err = testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "down", "--images")
	require.NoError(t, err)

	c := projectClient(ctx, t, pn)
	conn, err := c.Connection()
	require.NoError(t, err)

	_, _, err = conn.GetImageAlias(ctx, c.IncusProject(), "docker.io/library/busybox:1.36-glibc", nil)
	require.Error(t, err, "the image the instance ran must be removed by down --images")
}

func TestE2EUpDownWithVolume(t *testing.T) {
	t.Parallel()
	testlib.SkipE2E(t)

	ctx := t.Context()
	pn := t.Name()
	compose := testlib.Fixture(t, "with-volume", "compose.yaml")

	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	tests := []e2eTest{
		{
			name: "up with-volume",
			args: []string{"-f", compose, "up", "--detach"},
		},
		{
			name: "list with-volume",
			args: []string{"-f", compose, "list"},
		},
	}

	runE2ETests(ctx, t, pn, tests)
}

// TestE2EUpReconcilesToReplicas verifies docker-parity scaling: a plain `up`
// reconciles a service to deploy.replicas in both directions. A manual --scale
// applies only to that invocation; the next plain `up` restores replicas.
func TestE2EUpReconcilesToReplicas(t *testing.T) {
	t.Parallel()
	testlib.SkipE2E(t)

	ctx := t.Context()
	pn := t.Name()
	compose := testlib.Fixture(t, "downscale", "compose.yaml")

	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	// Baseline: deploy.replicas=3.
	_, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "up", "--detach")
	require.NoError(t, err)

	c := projectClient(ctx, t, pn)
	allNames := []string{"web-1", "web-2", "web-3", "web-4", "web-5"}
	assertCount := func(want int) {
		t.Helper()
		for i, name := range allNames {
			ok, err := c.InstanceExists(name)
			require.NoError(t, err)
			require.Equal(t, i < want, ok, "instance %q existence (want %d running)", name, want)
		}
	}
	assertCount(3)

	// Manual downscale to 1.
	_, err = testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "up", "--detach", "--scale=web=1")
	require.NoError(t, err)
	assertCount(1)

	// Plain up restores replicas=3 (scales back up).
	_, err = testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "up", "--detach")
	require.NoError(t, err)
	assertCount(3)

	// Manual upscale to 5.
	_, err = testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "up", "--detach", "--scale=web=5")
	require.NoError(t, err)
	assertCount(5)

	// Plain up reconciles back down to replicas=3.
	_, err = testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "up", "--detach")
	require.NoError(t, err)
	assertCount(3)
}

// TestE2EUpRecreatesOnImageChange pins that up replaces an instance whose image
// in the project moved off the one it was created from, under every pull policy,
// and that `pull` followed by a plain `up` rolls a moved tag out (#271).
func TestE2EUpRecreatesOnImageChange(t *testing.T) {
	t.Parallel()
	testlib.SkipE2E(t)

	ctx := t.Context()
	pn := t.Name()

	// Two tags of one image, so the fingerprint the pull lands differs.
	dir := testlib.WriteTempFiles(t, map[string]string{
		"compose.yaml": `services:
  web:
    image: docker.io/library/busybox:1.36-glibc
    x-incus:
      oci.entrypoint: sh
`,
		"compose-new.yaml": `services:
  web:
    image: docker.io/library/busybox:1.37-glibc
    x-incus:
      oci.entrypoint: sh
`,
	})
	oldCompose := filepath.Join(dir, "compose.yaml")
	newCompose := filepath.Join(dir, "compose-new.yaml")

	testlib.CleanupCompose(t, pn, "-f", oldCompose, "down", "--project")

	runE2ETests(ctx, t, pn, []e2eTest{
		{
			name: "up on the old image",
			args: []string{"-f", oldCompose, "up", "--detach"},
		},
	})

	c := projectClient(ctx, t, pn)
	conn, err := c.Connection()
	require.NoError(t, err)

	inst, _, err := conn.GetInstance(ctx, c.IncusProject(), "web-1", nil)
	require.NoError(t, err)

	created := inst.Config["volatile.base_image"]
	require.NotEmpty(t, created)

	// The new tag changes the service hash, which recreates on its own; an
	// unlabelled instance leaves the image as the only reason.
	err = conn.PatchInstanceConfig(ctx, c.IncusProject(), "web-1", map[string]string{client.ConfigHashKey: ""})
	require.NoError(t, err)

	inst, _, err = conn.GetInstance(ctx, c.IncusProject(), "web-1", nil)
	require.NoError(t, err)
	require.NotContains(t, inst.Config, client.ConfigHashKey)

	runE2ETests(ctx, t, pn, []e2eTest{
		{
			name: "up on the new image without a pull policy",
			args: []string{"-f", newCompose, "up", "--detach"},
		},
	})

	inst, _, err = conn.GetInstance(ctx, c.IncusProject(), "web-1", nil)
	require.NoError(t, err)
	assert.NotEqual(t, created, inst.Config["volatile.base_image"], "the new image must reach the instance without a pull policy")
	assert.Equal(t, "Running", inst.Status)

	// The recreate above deleted the old image as dangling (features.images
	// defaults to on). Re-pull it so the alias move below has a target; the
	// tag is immutable so the fingerprint is the same.
	runE2ETests(ctx, t, pn, []e2eTest{
		{
			name: "re-pull the old image",
			args: []string{"-f", oldCompose, "pull"},
		},
	})

	tag := "docker.io/library/busybox:1.37-glibc"

	// Stands in for a registry tag moving, which a test cannot do: the project
	// holds the tag on an older image than the registry, and the instance runs
	// it.
	_, _, err = conn.RawQuery(ctx, http.MethodPut,
		"/1.0/images/aliases/"+url.PathEscape(tag)+"?project="+url.QueryEscape(c.IncusProject()),
		incusApi.ImageAliasesEntryPut{Target: created}, "")
	require.NoError(t, err)

	runE2ETests(ctx, t, pn, []e2eTest{
		{
			name: "up on the tag moved in the store",
			args: []string{"-f", newCompose, "up", "--detach"},
		},
	})

	inst, _, err = conn.GetInstance(ctx, c.IncusProject(), "web-1", nil)
	require.NoError(t, err)
	require.Equal(t, created, inst.Config["volatile.base_image"], "setup: the instance runs the older image under the tag")

	runE2ETests(ctx, t, pn, []e2eTest{
		{
			name: "pull the tag back from the registry",
			args: []string{"-f", newCompose, "pull"},
		},
	})

	// What pull put in the project, not what the first up took: that came from
	// the shared cache, which can be older than the registry.
	alias, _, err := conn.GetImageAlias(ctx, c.IncusProject(), tag, nil)
	require.NoError(t, err)
	require.NotEqual(t, created, alias.Target, "pull must replace the older image")

	runE2ETests(ctx, t, pn, []e2eTest{
		{
			name: "up after pull",
			args: []string{"-f", newCompose, "up", "--detach"},
		},
	})

	inst, _, err = conn.GetInstance(ctx, c.IncusProject(), "web-1", nil)
	require.NoError(t, err)
	assert.Equal(t, alias.Target, inst.Config["volatile.base_image"], "the pulled image must reach the instance")
	assert.Equal(t, "Running", inst.Status)

	runE2ETests(ctx, t, pn, []e2eTest{
		{
			name: "up again with --pull always",
			args: []string{"-f", newCompose, "up", "--detach", "--pull", "always"},
		},
	})

	inst, _, err = conn.GetInstance(ctx, c.IncusProject(), "web-1", nil)
	require.NoError(t, err)
	assert.Equal(t, alias.Target, inst.Config["volatile.base_image"], "an unchanged image must not recreate")
}

// TestE2EUpRecreateRemovesOldImage verifies a recreate on a config-hash
// change removes the image the stale instance ran, not just the instance.
func TestE2EUpRecreateRemovesOldImage(t *testing.T) {
	t.Parallel()
	testlib.SkipE2E(t)

	ctx := t.Context()
	pn := t.Name()

	dir := testlib.WriteTempFiles(t, map[string]string{
		"compose.yaml": `services:
  web:
    image: docker.io/library/busybox:1.36-glibc
    x-incus:
      oci.entrypoint: sh
`,
	})
	compose := filepath.Join(dir, "compose.yaml")

	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	_, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "up", "--detach")
	require.NoError(t, err)

	c := projectClient(ctx, t, pn)
	conn, err := c.Connection()
	require.NoError(t, err)

	inst, _, err := conn.GetInstance(ctx, c.IncusProject(), "web-1", nil)
	require.NoError(t, err)
	created := inst.Config["volatile.base_image"]
	require.NotEmpty(t, created)

	// A new tag changes the service hash, so the next up recreates.
	err = os.WriteFile(compose, []byte(`services:
  web:
    image: docker.io/library/busybox:1.37-glibc
    x-incus:
      oci.entrypoint: sh
`), 0o644)
	require.NoError(t, err)

	_, err = testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "up", "--detach")
	require.NoError(t, err)

	inst, _, err = conn.GetInstance(ctx, c.IncusProject(), "web-1", nil)
	require.NoError(t, err)
	require.NotEqual(t, created, inst.Config["volatile.base_image"])

	_, _, err = conn.GetImageAlias(ctx, c.IncusProject(), "docker.io/library/busybox:1.36-glibc", nil)
	require.Error(t, err, "the image the stale instance ran must be removed by the recreate")
}

// TestE2EUpRecreateKeepsMovedAliasImage verifies the recreate leaves the image
// a moved alias points at alone: the alias may already name the new image
// while the stale instance still runs the old one, and Delete removes
// whatever the alias points at now.
func TestE2EUpRecreateKeepsMovedAliasImage(t *testing.T) {
	t.Parallel()
	testlib.SkipE2E(t)

	ctx := t.Context()
	pn := t.Name()

	dir := testlib.WriteTempFiles(t, map[string]string{
		"compose.yaml": `services:
  web:
    image: docker.io/library/busybox:1.36-glibc
    x-incus:
      oci.entrypoint: sh
`,
		"compose-new.yaml": `services:
  web:
    image: docker.io/library/busybox:1.37-glibc
    x-incus:
      oci.entrypoint: sh
`,
	})
	compose := filepath.Join(dir, "compose.yaml")
	newCompose := filepath.Join(dir, "compose-new.yaml")

	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	_, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "up", "--detach")
	require.NoError(t, err)

	c := projectClient(ctx, t, pn)
	conn, err := c.Connection()
	require.NoError(t, err)

	inst, _, err := conn.GetInstance(ctx, c.IncusProject(), "web-1", nil)
	require.NoError(t, err)
	created := inst.Config["volatile.base_image"]
	require.NotEmpty(t, created)

	// Put the other tag's image in the project, then move the running tag's
	// alias onto it: the instance still runs the old fingerprint while the
	// alias already names the new image.
	_, err = testlib.RunCompose(ctx, t, pn, "", nil, "-f", newCompose, "pull")
	require.NoError(t, err)

	moved, _, err := conn.GetImageAlias(ctx, c.IncusProject(), "docker.io/library/busybox:1.37-glibc", nil)
	require.NoError(t, err)

	tag := "docker.io/library/busybox:1.36-glibc"
	_, _, err = conn.RawQuery(ctx, http.MethodPut,
		"/1.0/images/aliases/"+url.PathEscape(tag)+"?project="+url.QueryEscape(c.IncusProject()),
		incusApi.ImageAliasesEntryPut{Target: moved.Target}, "")
	require.NoError(t, err)

	// The hash key out, so the moved image is the only reason to recreate.
	err = conn.PatchInstanceConfig(ctx, c.IncusProject(), "web-1", map[string]string{client.ConfigHashKey: ""})
	require.NoError(t, err)

	_, err = testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "up", "--detach")
	require.NoError(t, err)

	alias, _, err := conn.GetImageAlias(ctx, c.IncusProject(), tag, nil)
	require.NoError(t, err)
	require.Equal(t, moved.Target, alias.Target, "the recreate must not remove the image the moved alias points at")

	inst, _, err = conn.GetInstance(ctx, c.IncusProject(), "web-1", nil)
	require.NoError(t, err)
	require.Equal(t, moved.Target, inst.Config["volatile.base_image"])
}

// upOnImageOverride brings compose up, then does what an updater does: stops
// web-1, rebuilds it onto overrideTag, which overrideCompose names, sets the
// image override and starts it. It answers the project client and the
// fingerprint web-1 runs.
func upOnImageOverride(ctx context.Context, t *testing.T, pn string, compose string, overrideCompose string, overrideTag string) (*client.Client, string) {
	t.Helper()

	runE2ETests(ctx, t, pn, []e2eTest{
		{
			name: "up on the service's image",
			args: []string{"-f", compose, "up", "--detach"},
		},
		{
			name: "pull the image the updater moves to",
			args: []string{"-f", overrideCompose, "pull"},
		},
	})

	c := projectClient(ctx, t, pn)
	conn, err := c.Connection()
	require.NoError(t, err)

	inst, _, err := conn.GetInstance(ctx, c.IncusProject(), "web-1", nil)
	require.NoError(t, err)

	serviceImage := inst.Config["user.image_alias"]
	require.NotEmpty(t, serviceImage)

	hash := inst.Config[client.ConfigHashKey]
	require.NotEmpty(t, hash)

	alias, _, err := conn.GetImageAlias(ctx, c.IncusProject(), overrideTag, nil)
	require.NoError(t, err)
	require.NotEqual(t, inst.Config["volatile.base_image"], alias.Target, "setup: the two tags must be different images")

	op, err := conn.UpdateInstanceState(ctx, c.IncusProject(), "web-1", incusApi.InstanceStatePut{Action: "stop", Timeout: -1, Force: true}, "")
	require.NoError(t, err)
	_, err = iclient.WaitOperation(ctx, op)
	require.NoError(t, err)

	resp, _, err := conn.RawQuery(ctx, http.MethodPost,
		"/1.0/instances/web-1/rebuild?project="+url.QueryEscape(c.IncusProject()),
		incusApi.InstanceRebuildPost{Source: incusApi.InstanceSource{Type: "image", Fingerprint: alias.Target}}, "")
	require.NoError(t, err)
	rebuild, err := resp.MetadataAsOperation()
	require.NoError(t, err)
	done, err := conn.WaitOperationID(ctx, c.IncusProject(), rebuild.ID)
	require.NoError(t, err)
	require.Empty(t, done.Err)

	err = conn.PatchInstanceConfig(ctx, c.IncusProject(), "web-1", map[string]string{
		client.ImageOverrideKey:   overrideTag,
		client.ImageOverrideOfKey: serviceImage,
	})
	require.NoError(t, err)

	op, err = conn.UpdateInstanceState(ctx, c.IncusProject(), "web-1", incusApi.InstanceStatePut{Action: "start", Timeout: -1}, "")
	require.NoError(t, err)
	_, err = iclient.WaitOperation(ctx, op)
	require.NoError(t, err)

	inst, _, err = conn.GetInstance(ctx, c.IncusProject(), "web-1", nil)
	require.NoError(t, err)
	require.Equal(t, alias.Target, inst.Config["volatile.base_image"], "setup: the rebuild must land the override image")
	require.Equal(t, serviceImage, inst.Config["user.image_alias"], "a rebuild must keep the user keys")
	require.Equal(t, hash, inst.Config[client.ConfigHashKey], "a rebuild must keep the config hash")

	return c, alias.Target
}

// TestE2EUpKeepsImageOverride pins that up, with or without --pull always,
// leaves an instance an updater rebuilt onto another image, and marked so with
// an image override, on that image.
func TestE2EUpKeepsImageOverride(t *testing.T) {
	t.Parallel()
	testlib.SkipE2E(t)

	ctx := t.Context()
	pn := t.Name()

	dir := testlib.WriteTempFiles(t, map[string]string{
		"compose.yaml": `services:
  web:
    image: docker.io/library/busybox:1.36-glibc
    x-incus:
      oci.entrypoint: sh
`,
		"compose-new.yaml": `services:
  web:
    image: docker.io/library/busybox:1.37-glibc
    x-incus:
      oci.entrypoint: sh
`,
	})
	compose := filepath.Join(dir, "compose.yaml")
	newTag := "docker.io/library/busybox:1.37-glibc"

	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	c, override := upOnImageOverride(ctx, t, pn, compose, filepath.Join(dir, "compose-new.yaml"), newTag)
	conn, err := c.Connection()
	require.NoError(t, err)

	inst, _, err := conn.GetInstance(ctx, c.IncusProject(), "web-1", nil)
	require.NoError(t, err)
	rebuilt := inst.Config["volatile.uuid"]
	serviceImage := inst.Config["user.image_alias"]

	for _, args := range [][]string{
		{"-f", compose, "up", "--detach"},
		{"-f", compose, "up", "--detach", "--pull", "always"},
	} {
		runE2ETests(ctx, t, pn, []e2eTest{
			{
				name: strings.Join(args[2:], " "),
				args: args,
			},
		})

		inst, _, err = conn.GetInstance(ctx, c.IncusProject(), "web-1", nil)
		require.NoError(t, err)
		assert.Equal(t, rebuilt, inst.Config["volatile.uuid"], "an override in force must not recreate")
		assert.Equal(t, override, inst.Config["volatile.base_image"], "an override in force must not be undone")
		assert.Equal(t, newTag, inst.Config[client.ImageOverrideKey])
		assert.Equal(t, "Running", inst.Status)
	}

	// --recreate takes the project down first, so nothing is left to carry
	// the override over: the instance comes back from the compose file.
	runE2ETests(ctx, t, pn, []e2eTest{
		{
			name: "up --recreate",
			args: []string{"-f", compose, "up", "--detach", "--recreate"},
		},
	})

	service, _, err := conn.GetImageAlias(ctx, c.IncusProject(), serviceImage, nil)
	require.NoError(t, err)

	inst, _, err = conn.GetInstance(ctx, c.IncusProject(), "web-1", nil)
	require.NoError(t, err)
	assert.Equal(t, service.Target, inst.Config["volatile.base_image"], "--recreate must use the compose file's image")
	assert.NotContains(t, inst.Config, client.ImageOverrideKey)
	assert.NotContains(t, inst.Config, client.ImageOverrideOfKey)
}

// TestE2EUpRecreatesOnImageOverride pins that a change to the rest of the
// service recreates an instance with an image override in force on the
// override, bringing it back if the project lost it, that an override image
// that cannot be had fails up without tearing the instance down, and that
// naming another image in the compose file drops the override.
func TestE2EUpRecreatesOnImageOverride(t *testing.T) {
	t.Parallel()
	testlib.SkipE2E(t)

	ctx := t.Context()
	pn := t.Name()

	dir := testlib.WriteTempFiles(t, map[string]string{
		"compose.yaml": `services:
  web:
    image: docker.io/library/busybox:1.36-glibc
    environment:
      STEP: one
    x-incus:
      oci.entrypoint: sh
`,
		"compose-env.yaml": `services:
  web:
    image: docker.io/library/busybox:1.36-glibc
    environment:
      STEP: two
    x-incus:
      oci.entrypoint: sh
`,
		"compose-moved.yaml": `services:
  web:
    image: docker.io/library/busybox:1.35-glibc
    environment:
      STEP: two
    x-incus:
      oci.entrypoint: sh
`,
		"compose-new.yaml": `services:
  web:
    image: docker.io/library/busybox:1.37-glibc
    x-incus:
      oci.entrypoint: sh
`,
	})
	compose := filepath.Join(dir, "compose.yaml")
	envCompose := filepath.Join(dir, "compose-env.yaml")
	movedCompose := filepath.Join(dir, "compose-moved.yaml")
	newTag := "docker.io/library/busybox:1.37-glibc"

	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	c, override := upOnImageOverride(ctx, t, pn, compose, filepath.Join(dir, "compose-new.yaml"), newTag)
	conn, err := c.Connection()
	require.NoError(t, err)

	inst, _, err := conn.GetInstance(ctx, c.IncusProject(), "web-1", nil)
	require.NoError(t, err)
	serviceImage := inst.Config["user.image_alias"]
	rebuilt := inst.Config["volatile.uuid"]

	// The recreate has to bring the override back into the project itself.
	op, err := conn.DeleteImage(ctx, c.IncusProject(), override)
	require.NoError(t, err)
	_, err = iclient.WaitOperation(ctx, op)
	require.NoError(t, err)

	runE2ETests(ctx, t, pn, []e2eTest{
		{
			name: "up on a changed environment",
			args: []string{"-f", envCompose, "up", "--detach"},
		},
	})

	ensured, _, err := conn.GetImageAlias(ctx, c.IncusProject(), newTag, nil)
	require.NoError(t, err, "the recreate must ensure the override image")

	inst, _, err = conn.GetInstance(ctx, c.IncusProject(), "web-1", nil)
	require.NoError(t, err)
	assert.NotEqual(t, rebuilt, inst.Config["volatile.uuid"], "a changed service must recreate")
	assert.Equal(t, "two", inst.Config["environment.STEP"])
	assert.Equal(t, ensured.Target, inst.Config["volatile.base_image"], "the recreate must use the override")
	assert.Equal(t, newTag, inst.Config[client.ImageOverrideKey])
	assert.Equal(t, serviceImage, inst.Config[client.ImageOverrideOfKey])
	assert.Equal(t, serviceImage, inst.Config["user.image_alias"])
	assert.Equal(t, "Running", inst.Status)

	recreated := inst.Config["volatile.uuid"]

	runE2ETests(ctx, t, pn, []e2eTest{
		{
			name: "up again",
			args: []string{"-f", envCompose, "up", "--detach"},
		},
	})

	inst, _, err = conn.GetInstance(ctx, c.IncusProject(), "web-1", nil)
	require.NoError(t, err)
	assert.Equal(t, recreated, inst.Config["volatile.uuid"], "the carried override must still be in force")

	// An override image that cannot be had fails the batch before the
	// teardown, so the instance keeps running where it was.
	err = conn.PatchInstanceConfig(ctx, c.IncusProject(), "web-1", map[string]string{
		client.ImageOverrideKey: "docker.io/library/busybox:no-such-tag",
	})
	require.NoError(t, err)

	runE2ETests(ctx, t, pn, []e2eTest{
		{
			name:    "up with an unusable override",
			args:    []string{"-f", compose, "up", "--detach"},
			wantErr: true,
		},
	})

	inst, _, err = conn.GetInstance(ctx, c.IncusProject(), "web-1", nil)
	require.NoError(t, err)
	assert.Equal(t, recreated, inst.Config["volatile.uuid"], "a failed override must not tear the instance down")
	assert.Equal(t, "Running", inst.Status)

	runE2ETests(ctx, t, pn, []e2eTest{
		{
			name: "up on another image",
			args: []string{"-f", movedCompose, "up", "--detach"},
		},
	})

	moved, _, err := conn.GetImageAlias(ctx, c.IncusProject(), "docker.io/library/busybox:1.35-glibc", nil)
	require.NoError(t, err)

	inst, _, err = conn.GetInstance(ctx, c.IncusProject(), "web-1", nil)
	require.NoError(t, err)
	assert.Equal(t, moved.Target, inst.Config["volatile.base_image"], "the file's new image must win over the override")
	assert.NotContains(t, inst.Config, client.ImageOverrideKey)
	assert.NotContains(t, inst.Config, client.ImageOverrideOfKey)
	assert.Equal(t, "Running", inst.Status)
}

// TestE2EUpRecreateChanged pins that ps flags a drifted instance and up
// recreates only that one.
func TestE2EUpRecreateChanged(t *testing.T) {
	t.Parallel()
	testlib.SkipE2E(t)

	ctx := t.Context()
	pn := t.Name()

	service := func(name, env string) string {
		return `  ` + name + `:
    image: docker.io/library/busybox:1.36-glibc
    environment:
      FOO: ` + env + `
    x-incus:
      oci.entrypoint: sh
`
	}

	dir := testlib.WriteTempFiles(t, map[string]string{
		"compose.yaml":     "services:\n" + service("web", "one") + service("db", "one"),
		"compose-new.yaml": "services:\n" + service("web", "two") + service("db", "one"),
	})
	oldCompose := filepath.Join(dir, "compose.yaml")
	newCompose := filepath.Join(dir, "compose-new.yaml")

	testlib.CleanupCompose(t, pn, "-f", oldCompose, "down", "--project")

	runE2ETests(ctx, t, pn, []e2eTest{
		{
			name: "up",
			args: []string{"-f", oldCompose, "up", "--detach"},
		},
	})

	c := projectClient(ctx, t, pn)
	conn, err := c.Connection()
	require.NoError(t, err)

	get := func(name string) *incusApi.InstanceFull {
		inst, _, err := conn.GetInstance(ctx, c.IncusProject(), name, nil)
		require.NoError(t, err)
		return inst
	}

	hashes, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", oldCompose, "config", "--hash", "*")
	require.NoError(t, err)

	webHash := get("web-1").Config[client.ConfigHashKey]
	dbHash := get("db-1").Config[client.ConfigHashKey]
	require.NotEmpty(t, webHash, "create must write the hash label")
	require.NotEmpty(t, dbHash, "create must write the hash label")
	assert.Contains(t, hashes, "web "+webHash+"\n")
	assert.Contains(t, hashes, "db "+dbHash+"\n")

	webUUID := get("web-1").Config["volatile.uuid"]
	dbUUID := get("db-1").Config["volatile.uuid"]

	out, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", newCompose, "ps", "--format", "json")
	require.NoError(t, err)
	assert.Equal(t, 1, strings.Count(out, `"config_changed": true`), "only the edited service changed")

	runE2ETests(ctx, t, pn, []e2eTest{
		{
			name: "up on the edited file",
			args: []string{"-f", newCompose, "up", "--detach"},
		},
	})

	web := get("web-1")
	assert.NotEqual(t, webUUID, web.Config["volatile.uuid"], "the edited service must be recreated")
	assert.Equal(t, "two", web.Config["environment.FOO"])
	assert.Equal(t, dbUUID, get("db-1").Config["volatile.uuid"], "the untouched service must stay")

	hashes, err = testlib.RunCompose(ctx, t, pn, "", nil, "-f", newCompose, "config", "--hash", "web")
	require.NoError(t, err)
	require.NotEmpty(t, web.Config[client.ConfigHashKey])
	assert.NotEqual(t, webHash, web.Config[client.ConfigHashKey], "the recreated instance carries the new hash")
	assert.Equal(t, "web "+web.Config[client.ConfigHashKey]+"\n", hashes)
}

func TestE2ENetworkACL_Bridge(t *testing.T) {
	t.Parallel()
	testlib.SkipE2E(t)
	testlib.SkipNoExtension(t, shared.Incus75Extension, "Network ACLs require incus 7.5")

	ctx := t.Context()
	pn := t.Name()

	dir := testlib.WriteTempFiles(t, map[string]string{
		"compose.yaml": `services:
  web:
    image: docker.io/library/busybox:1.36-glibc
    x-incus:
      oci.entrypoint: sh
    networks:
      - frontend
  db:
    image: docker.io/library/busybox:1.36-glibc
    x-incus:
      oci.entrypoint: sh
    networks:
      - backend

networks:
  frontend:
    driver: bridge
  backend:
    driver: bridge
    x-incus-compose:
      acl:
        ingress:
          - from: frontend
            ports: ["5432"]
        egress:
          - to: any
            ports: ["53/udp", "443/tcp"]
`,
	})
	compose := filepath.Join(dir, "compose.yaml")

	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	_, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "up", "--detach", "--no-start", "--no-healthd", "--network-driver=bridge")
	require.NoError(t, err)

	c := projectClient(ctx, t, pn)
	conn, err := c.Connection()
	require.NoError(t, err)

	frontIncusName := client.SanitizeNetworkName(strings.ToLower(pn), "ic-", "frontend")
	backIncusName := client.SanitizeNetworkName(strings.ToLower(pn), "ic-", "backend")

	frontNW, _, err := conn.GetNetwork(ctx, incusApi.ProjectDefaultName, frontIncusName)
	require.NoError(t, err)

	var subnets []string
	for _, key := range []string{"ipv4.address", "ipv6.address"} {
		if v := frontNW.Config[key]; v != "" && v != "none" {
			subnets = append(subnets, v)
		}
	}
	require.NotEmpty(t, subnets)

	backNW, _, err := conn.GetNetwork(ctx, incusApi.ProjectDefaultName, backIncusName)
	require.NoError(t, err)
	assert.Contains(t, backNW.Config["security.acls"], backIncusName)

	acl, _, err := conn.GetNetworkACL(ctx, incusApi.ProjectDefaultName, backIncusName)
	require.NoError(t, err)
	require.Len(t, acl.Ingress, 1)
	assert.Equal(t, "5432", acl.Ingress[0].DestinationPort)
	assert.Equal(t, "tcp", acl.Ingress[0].Protocol)
	assert.NotEmpty(t, acl.Ingress[0].Source)

	require.Len(t, acl.Egress, 2)
	assert.Equal(t, "udp", acl.Egress[0].Protocol)
	assert.Equal(t, "53", acl.Egress[0].DestinationPort)
	assert.Equal(t, "tcp", acl.Egress[1].Protocol)
	assert.Equal(t, "443", acl.Egress[1].DestinationPort)
}

func TestE2ENetworkACL_OVN(t *testing.T) {
	t.Parallel()
	testlib.SkipE2E(t)
	testlib.SkipNoExtension(t, shared.Incus75Extension, "Network ACLs require incus 7.5")

	ctx := t.Context()

	gc, err := client.NewTestClient(ctx)
	require.NoError(t, err)

	ovn, err := gc.DetectOVN()
	require.NoError(t, err)
	if !ovn {
		t.Skip("no OVN on this server")
	}

	pn := t.Name()

	dir := testlib.WriteTempFiles(t, map[string]string{
		"compose.yaml": `services:
  web:
    image: docker.io/library/busybox:1.36-glibc
    x-incus:
      oci.entrypoint: sh
    networks:
      - frontend
  db:
    image: docker.io/library/busybox:1.36-glibc
    x-incus:
      oci.entrypoint: sh
    networks:
      - backend

networks:
  frontend:
    driver: ovn
  backend:
    driver: ovn
    x-incus-compose:
      acl:
        default:
          ingress: drop
          egress: reject
        ingress:
          - from: frontend
            ports: ["5432"]
`,
	})
	compose := filepath.Join(dir, "compose.yaml")

	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	_, err = testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "up", "--detach", "--no-start", "--no-healthd")
	require.NoError(t, err)

	c := projectClient(ctx, t, pn)
	conn, err := c.Connection()
	require.NoError(t, err)

	incusProj := c.IncusProject()
	frontIncusName := client.SanitizeNetworkName(strings.ToLower(pn), "ic-", "frontend")
	backIncusName := client.SanitizeNetworkName(strings.ToLower(pn), "ic-", "backend")

	backNW, _, err := conn.GetNetwork(ctx, incusProj, backIncusName)
	require.NoError(t, err)
	assert.Equal(t, "drop", backNW.Config["security.acls.default.ingress.action"])
	assert.Equal(t, "reject", backNW.Config["security.acls.default.egress.action"])
	assert.Contains(t, backNW.Config["security.acls"], backIncusName)

	wantPeer := client.SanitizePeerName(incusProj, frontIncusName)
	wantRecip := client.SanitizePeerName(incusProj, backIncusName)

	acl, _, err := conn.GetNetworkACL(ctx, incusProj, backIncusName)
	require.NoError(t, err)
	require.Len(t, acl.Ingress, 1)
	assert.Equal(t, "@"+backIncusName+"/"+wantPeer, acl.Ingress[0].Source)
	assert.Equal(t, "5432", acl.Ingress[0].DestinationPort)

	peer, _, err := conn.GetNetworkPeer(ctx, incusProj, backIncusName, wantPeer)
	require.NoError(t, err)
	assert.Equal(t, incusApi.NetworkStatusCreated, peer.Status)

	recip, _, err := conn.GetNetworkPeer(ctx, incusProj, frontIncusName, wantRecip)
	require.NoError(t, err)
	assert.Equal(t, incusApi.NetworkStatusCreated, recip.Status)
}

func TestE2ENetworkACL_RejectsGlobalNetwork(t *testing.T) {
	t.Parallel()
	testlib.SkipE2E(t)
	testlib.SkipNoExtension(t, shared.Incus75Extension, "Network ACLs require incus 7.5")

	ctx := t.Context()

	gc, err := client.NewTestClient(ctx)
	require.NoError(t, err)

	ovn, err := gc.DetectOVN()
	require.NoError(t, err)
	if !ovn {
		t.Skip("no OVN on this server")
	}

	pn := t.Name()

	dir := testlib.WriteTempFiles(t, map[string]string{
		"compose.yaml": `services:
  app:
    image: docker.io/library/busybox:1.36-glibc
    x-incus:
      oci.entrypoint: sh
    networks:
      - appnet

networks:
  appnet:
    driver: ovn
    x-incus-compose:
      acl:
        default:
          egress: drop
        egress:
          - to: incus-compose:icompose0
            ports: ["53/udp", "53/tcp"]
`,
	})
	compose := filepath.Join(dir, "compose.yaml")

	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	_, stderr, err := testlib.RunComposeStderr(ctx, t, pn, "", nil, "-f", compose, "up", "--detach", "--no-start", "--no-healthd")
	require.Error(t, err, "up must refuse ACL targeting icompose0")
	assert.Contains(t, stderr, defaultGlobalNetwork)

	conn, err := gc.Connection()
	require.NoError(t, err)

	incusProj := client.SanitizeProjectName(pn)
	appIncusName := client.SanitizeNetworkName(strings.ToLower(pn), "ic-", "appnet")
	recipName := client.SanitizePeerName(incusProj, appIncusName)

	peers, err := conn.GetNetworkPeers(ctx, defaultGlobalProject, defaultGlobalNetwork)
	if err == nil {
		for _, peer := range peers {
			assert.NotEqual(t, recipName, peer.Name, "must not leave ACL peer on icompose0")
		}
	}

	_, downStderr, err := testlib.RunComposeStderr(ctx, t, pn, "", nil, "-f", compose, "down", "--project")
	require.NoError(t, err, "down must succeed even while the offending rule is still in compose.yaml")
	assert.Contains(t, downStderr, "ACL target references internal network")
}

func TestE2ENetworkACL_DNS_OVN(t *testing.T) {
	t.Parallel()
	testlib.SkipE2E(t)
	testlib.SkipNoExtension(t, shared.Incus75Extension, "Network ACLs require incus 7.5")

	ctx := t.Context()

	gc, err := client.NewTestClient(ctx)
	require.NoError(t, err)

	ovn, err := gc.DetectOVN()
	require.NoError(t, err)
	if !ovn {
		t.Skip("no OVN on this server")
	}

	pn := t.Name()

	dir := testlib.WriteTempFiles(t, map[string]string{
		"compose.yaml": `services:
  app:
    image: docker.io/library/busybox:1.36-glibc
    x-incus:
      oci.entrypoint: sh
    networks:
      - appnet

networks:
  appnet:
    driver: ovn
    x-incus-compose:
      acl:
        default:
          ingress: reject
          egress: reject
        egress:
          - to: "@ic-dns"
            ports: ["53/udp", "53/tcp"]
`,
	})
	compose := filepath.Join(dir, "compose.yaml")

	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	_, err = testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "up", "--detach", "--no-healthd")
	require.NoError(t, err)

	c := projectClient(ctx, t, pn)
	conn, err := c.Connection()
	require.NoError(t, err)

	dnsAddrs, err := resolveDNSIPs(ctx, c, 30*time.Second)
	require.NoError(t, err)
	wantSubject := formatHostCIDRs(dnsAddrs)

	incusProj := c.IncusProject()
	appIncusName := client.SanitizeNetworkName(strings.ToLower(pn), "ic-", "appnet")

	acl, _, err := conn.GetNetworkACL(ctx, incusProj, appIncusName)
	require.NoError(t, err)
	require.Len(t, acl.Egress, 2)
	assert.Equal(t, wantSubject, acl.Egress[0].Destination)
	assert.Equal(t, "udp", acl.Egress[0].Protocol)
	assert.Equal(t, "53", acl.Egress[0].DestinationPort)
	assert.Equal(t, wantSubject, acl.Egress[1].Destination)
	assert.Equal(t, "tcp", acl.Egress[1].Protocol)
	assert.Equal(t, "53", acl.Egress[1].DestinationPort)

	err = retry.New(
		retry.Context(ctx),
		retry.Attempts(15),
		retry.Delay(500*time.Millisecond),
		retry.DelayType(retry.FixedDelay),
		retry.LastErrorOnly(true),
	).Do(func() error {
		stdout := &bytes.Buffer{}
		stderr := &bytes.Buffer{}
		updates, execErr := conn.ExecInstance(ctx, incusProj, "app-1", incusApi.InstanceExecPost{
			Command: []string{"nslookup", "app"},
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
	require.NoError(t, err, "container with default egress reject and @ic-dns allow rule must resolve via ic-dns")
}

func TestE2ENetworkACL_DNS_Disabled(t *testing.T) {
	t.Parallel()
	testlib.SkipE2E(t)
	testlib.SkipNoExtension(t, shared.Incus75Extension, "Network ACLs require incus 7.5")

	ctx := t.Context()

	gc, err := client.NewTestClient(ctx)
	require.NoError(t, err)

	ovn, err := gc.DetectOVN()
	require.NoError(t, err)
	if !ovn {
		t.Skip("no OVN on this server")
	}

	pn := t.Name()

	dir := testlib.WriteTempFiles(t, map[string]string{
		"compose.yaml": `services:
  app:
    image: docker.io/library/busybox:1.36-glibc
    x-incus:
      oci.entrypoint: sh
    networks:
      - appnet

networks:
  appnet:
    driver: ovn
    x-incus-compose:
      acl:
        default:
          ingress: reject
          egress: reject
        egress:
          - to: "@ic-dns"
            ports: ["53/udp", "53/tcp"]
          - to: 203.0.113.10/32
            ports: ["443/tcp"]
`,
	})
	compose := filepath.Join(dir, "compose.yaml")

	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	_, stderr, err := testlib.RunComposeStderr(ctx, t, pn, "", nil, "-f", compose, "up", "--detach", "--no-start", "--no-healthd", "--no-dns")
	require.NoError(t, err)
	assert.Contains(t, stderr, "Skipping ACL rule for unresolved target")

	c := projectClient(ctx, t, pn)
	conn, err := c.Connection()
	require.NoError(t, err)

	incusProj := c.IncusProject()
	appIncusName := client.SanitizeNetworkName(strings.ToLower(pn), "ic-", "appnet")

	acl, _, err := conn.GetNetworkACL(ctx, incusProj, appIncusName)
	require.NoError(t, err)
	require.Len(t, acl.Egress, 1, "unresolved @ic-dns rules must be omitted, not widened to any")
	assert.Equal(t, "203.0.113.10/32", acl.Egress[0].Destination)
	assert.Equal(t, "443", acl.Egress[0].DestinationPort)
}

// TestE2ELogsServiceFilter verifies that `logs [SERVICE...]` filters to the
// named services (including scaled replicas) and rejects unknown service names.
func TestE2ELogsServiceFilter(t *testing.T) {
	t.Parallel()
	testlib.SkipE2E(t)

	ctx := t.Context()
	pn := t.Name()

	dir := testlib.WriteTempFiles(t, map[string]string{
		"compose.yaml": `services:
  web:
    image: docker.io/library/busybox:1.36-glibc
    entrypoint: ["/bin/sh", "-c", "echo web-log-line && exec sh"]
  db:
    image: docker.io/library/busybox:1.36-glibc
    entrypoint: ["/bin/sh", "-c", "echo db-log-line && exec sh"]
`,
	})
	compose := filepath.Join(dir, "compose.yaml")

	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	_, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "up", "--detach", "--no-healthd", "--no-dns", "--scale=web=2")
	require.NoError(t, err)

	webLogs, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "logs", "web")
	require.NoError(t, err)
	assert.Contains(t, webLogs, "web-1 | web-log-line")
	assert.Contains(t, webLogs, "web-2 | web-log-line")
	assert.NotContains(t, webLogs, "db-log-line")

	dbLogs, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "logs", "db")
	require.NoError(t, err)
	assert.Contains(t, dbLogs, "db-1 | db-log-line")
	assert.NotContains(t, dbLogs, "web-log-line")

	_, err = testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "logs", "nonexistent")
	require.Error(t, err)
}
