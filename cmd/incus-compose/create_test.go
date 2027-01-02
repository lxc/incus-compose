package main

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	incusApi "github.com/lxc/incus/v7/shared/api"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lxc/incus-compose/client"
	"github.com/lxc/incus-compose/internal/testlib"
)

func TestE2EUpRecreateFlags(t *testing.T) {
	t.Parallel()
	testlib.SkipE2E(t)

	ctx := t.Context()
	pn := t.Name()
	service := func(env string) string {
		return fmt.Sprintf(`services:
  web:
    image: docker.io/library/busybox:glibc
    command: ["sleep", "infinity"]
    environment:
      VALUE: %q
`, env)
	}
	dir := testlib.WriteTempFiles(t, map[string]string{"compose.yaml": service("one")})
	compose := filepath.Join(dir, "compose.yaml")
	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	up := func(args ...string) {
		_, err := testlib.RunCompose(ctx, t, pn, "", nil, append([]string{"-f", compose, "up", "--detach", "--no-healthd"}, args...)...)
		require.NoError(t, err)
	}
	up()

	c := projectClient(ctx, t, pn)
	conn, err := c.Connection()
	require.NoError(t, err)
	instance := func() *incusApi.InstanceFull {
		inst, _, err := conn.GetInstance(ctx, c.IncusProject(), "web-1", nil)
		require.NoError(t, err)
		return inst
	}

	network := ""
	for _, device := range instance().ExpandedDevices {
		if device["type"] == "nic" {
			network = device["network"]
		}
	}
	require.NotEmpty(t, network)
	err = conn.PatchNetwork(ctx, c.IncusProject(), network, incusApi.NetworkPut{Config: map[string]string{"user.marker": "kept"}}, "")
	require.NoError(t, err)

	first := instance().Config["volatile.uuid"]
	up("--force-recreate")
	second := instance().Config["volatile.uuid"]
	assert.NotEqual(t, first, second, "--force-recreate must recreate the instance")
	net, _, err := conn.GetNetwork(ctx, c.IncusProject(), network)
	require.NoError(t, err)
	assert.Equal(t, "kept", net.Config["user.marker"], "--force-recreate must keep the network")

	require.NoError(t, os.WriteFile(compose, []byte(service("two")), 0o600))
	up("--no-recreate", "--yes", "-V", "--wait")
	assert.Equal(t, second, instance().Config["volatile.uuid"], "--no-recreate must keep the changed instance")
	up()
	assert.NotEqual(t, second, instance().Config["volatile.uuid"], "a plain up must recreate the changed instance")
}

func TestE2ECreate(t *testing.T) {
	t.Parallel()
	testlib.SkipE2E(t)
	testlib.SkipLocalStorageCluster(t)

	ctx := t.Context()
	pn := t.Name()
	dir := testlib.WriteTempFiles(t, map[string]string{"compose.yaml": `services:
  web:
    image: docker.io/library/busybox:glibc
    command: ["sleep", "infinity"]
`})
	compose := filepath.Join(dir, "compose.yaml")
	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	create := func(args ...string) map[string]string {
		_, err := testlib.RunCompose(ctx, t, pn, "", nil, append([]string{"-f", compose, "create", "--no-healthd", "--no-dns"}, args...)...)
		require.NoError(t, err)

		c := projectClient(ctx, t, pn)
		conn, err := c.Connection()
		require.NoError(t, err)
		instances, err := conn.GetInstances(ctx, c.IncusProject(), nil)
		require.NoError(t, err)
		got := map[string]string{}
		for _, inst := range instances {
			got[inst.Name] = inst.Status
		}
		return got
	}

	assert.Equal(t, map[string]string{"web-1": "Stopped", "web-2": "Stopped"}, create("--scale", "web=2"))
	assert.Equal(t, map[string]string{"web-1": "Stopped"}, create(), "create must delete the surplus, like up")
}

func TestE2EUpNoAttach(t *testing.T) {
	t.Parallel()
	testlib.SkipE2E(t)

	ctx := t.Context()
	pn := t.Name()
	dir := testlib.WriteTempFiles(t, map[string]string{"compose.yaml": `services:
  loud:
    image: docker.io/library/busybox:glibc
    command: ["sh", "-c", "while true; do echo LOUD_MARKER; sleep 1; done"]
  quiet:
    image: docker.io/library/busybox:glibc
    command: ["sh", "-c", "while true; do echo QUIET_MARKER; sleep 1; done"]
`})
	compose := filepath.Join(dir, "compose.yaml")
	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	_, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "create", "--no-healthd", "--no-dns")
	require.NoError(t, err)

	cmd, stdout, stderr, err := testlib.StartCompose(ctx, t, pn, "", nil,
		"-f", compose, "up", "--no-healthd", "--no-dns", "--no-attach", "quiet")
	require.NoError(t, err)
	time.Sleep(20 * time.Second)
	require.NoError(t, cmd.Process.Signal(syscall.SIGINT))
	require.NoError(t, cmd.Wait(), stderr.String())

	assert.Contains(t, stdout.String(), "LOUD_MARKER")
	assert.NotContains(t, stdout.String(), "QUIET_MARKER")
}

// TestE2EUnsupported pins that what is not supported warns and exits 0.
func TestE2EUnsupported(t *testing.T) {
	t.Parallel()
	testlib.SkipE2E(t)

	dir := testlib.WriteTempFiles(t, map[string]string{"compose.yaml": `services:
  web:
    image: docker.io/library/busybox:glibc
    command: ["sleep", "${SECONDS_VAR:-1}"]
`})
	compose := filepath.Join(dir, "compose.yaml")

	for _, tt := range []struct {
		args    []string
		stdout  string
		stderr  string
		wantErr string
	}{
		{args: []string{"attach", "web"}, stderr: `Warning: "attach" is not supported; nothing was done`},
		{args: []string{"bridge", "convert"}, stderr: `Warning: "bridge" is not supported; nothing was done`},
		{args: []string{"stats", "--no-stream"}, stderr: `Warning: "stats" is not supported; nothing was done`},
		{args: []string{"wait", "--down-project", "web"}, stderr: `Warning: "wait" is not supported; nothing was done`},
		{args: []string{"commit", "web", "img"}, wantErr: `"commit" is not supported`},
		{args: []string{"export", "-o", "web.tar", "web"}, wantErr: `"export" is not supported`},
		{args: []string{"publish", "repo/app"}, wantErr: `"publish" is not supported`},
		{args: []string{"push", "--quiet", "web"}, wantErr: `"push" is not supported`},
		{args: []string{"up", "--exit-code-from", "web"}, wantErr: "--exit-code-from is not supported"},
		{args: []string{"build", "--check"}, stderr: "Warning: --check is not supported; nothing was done"},
		{args: []string{"config", "--services", "--lock-image-digests"}, stdout: "web\n", stderr: "Warning: --lock-image-digests is not supported and will be ignored"},
		{args: []string{"--compatibility", "config", "--services"}, stdout: "web\n", stderr: "Warning: --compatibility is not supported and will be ignored"},
		{args: []string{"config", "--no-interpolate"}, stdout: "${SECONDS_VAR:-1}"},
	} {
		stdout, stderr, err := testlib.RunComposeStderr(t.Context(), t, t.Name(), "", nil, append([]string{"-f", compose}, tt.args...)...)
		if tt.wantErr != "" {
			assert.ErrorContains(t, err, tt.wantErr, tt.args)
			continue
		}
		require.NoError(t, err, tt.args)
		assert.Contains(t, stdout, tt.stdout, tt.args)
		assert.Contains(t, stderr, tt.stderr, tt.args)
	}

	gc, err := client.NewTestClient(t.Context())
	require.NoError(t, err)
	require.NoError(t, gc.Connect())
	conn, err := gc.Connection()
	require.NoError(t, err)
	_, _, err = conn.GetProject(t.Context(), client.SanitizeProjectName(testlib.ProjectName(t.Name())))
	require.Error(t, err, "up --exit-code-from must fail before it creates anything")
}

func TestE2EDetailedBuildArgAndDependencies(t *testing.T) {
	t.Parallel()
	testlib.SkipE2EDetailed(t)
	testlib.SkipLocal(t)
	skipIfNoBuilder(t)

	pn := t.Name()
	tag := time.Now().UnixNano()
	dir := testlib.WriteTempFiles(t, map[string]string{
		"Dockerfile": "FROM docker.io/library/busybox:glibc\nARG NAME\nARG WHO=unset\nRUN echo marker-$NAME-$WHO\n",
		"compose.yaml": fmt.Sprintf(`services:
  base:
    image: localhost/build-arg-base-%[1]d:latest
    build:
      context: .
      no_cache: true
      args: {NAME: base}
  mid:
    image: localhost/build-arg-mid-%[1]d:latest
    build:
      context: .
      no_cache: true
      args: {NAME: mid}
    depends_on: [base]
  web:
    image: localhost/build-arg-web-%[1]d:latest
    build:
      context: .
      no_cache: true
      args: {NAME: web}
    depends_on: [mid]
`, tag),
	})
	compose := filepath.Join(dir, "compose.yaml")
	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	stdout, stderr, err := testlib.RunComposeStderr(t.Context(), t, pn, "", nil,
		"-f", compose, "build", "--build-arg", "WHO=cli", "--with-dependencies", "web")
	require.NoError(t, err, stdout+stderr)
	for _, name := range []string{"base", "mid", "web"} {
		assert.Contains(t, stdout+stderr, "marker-"+name+"-cli")
	}
}
