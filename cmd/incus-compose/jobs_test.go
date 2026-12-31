package main

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lxc/incus-compose/client"
	"github.com/lxc/incus-compose/internal/testlib"
	"github.com/lxc/incus-compose/project"
)

func TestBuildStaleBatchesJobs(t *testing.T) {
	t.Parallel()

	dir := testlib.WriteTempFiles(t, map[string]string{
		"compose.yaml": `name: test-batches-jobs
services:
  job:
    image: docker.io/alpine:edge
    deploy:
      update_config:
        parallelism: 1
  web:
    image: docker.io/alpine:edge
    deploy:
      update_config:
        parallelism: 1
`,
	})
	p, err := project.New().Load(t.Context(), project.LoadFiles([]string{filepath.Join(dir, "compose.yaml")}))
	require.NoError(t, err)

	c := client.NewOfflineClient(t.Context(), "default")
	job, err := c.Resource(client.KindInstance, "job-1", &client.InstanceConfig{ServiceName: "job", Job: true})
	require.NoError(t, err)
	web, err := c.Resource(client.KindInstance, "web-1", &client.InstanceConfig{
		ServiceName:  "web",
		Dependencies: map[string]string{"job-1": client.DependencyCompleted},
	})
	require.NoError(t, err)

	batches := buildStaleBatches(p, c, []client.Resource{job, web}, []string{"job", "web"})
	require.Len(t, batches, 1, "neither may start before the job has run")
	assert.False(t, batches[0].startInBatch)
	assert.Len(t, batches[0].instances, 2)
}

// TestE2EJobCompleted pins that a service starts only after the job it waits on
// has stopped, also when a run before left that job stopped.
func TestE2EJobCompleted(t *testing.T) {
	t.Parallel()
	testlib.SkipE2E(t)

	dir := testlib.WriteTempFiles(t, map[string]string{
		"compose.yaml": `services:
  slow:
    image: docker.io/alpine:latest
    restart: on-failure
    entrypoint: ["sh", "-c", "sleep 6; echo run >> /shared/runs; exit 3"]
    volumes: ["shared:/shared"]
  fast:
    image: docker.io/alpine:latest
    entrypoint: ["true"]
  web:
    image: docker.io/alpine:latest
    entrypoint: ["sh", "-c", "cp /shared/runs /seen; exec sh"]
    volumes: ["shared:/shared"]
    depends_on:
      slow: {condition: service_completed_successfully}
      fast: {condition: service_completed_successfully}
volumes:
  shared:
`,
	})
	compose := filepath.Join(dir, "compose.yaml")
	testlib.CleanupCompose(t, t.Name(), "-f", compose, "down", "--volumes", "--project")
	runIC := func(args ...string) (string, string, error) {
		return testlib.RunComposeStderr(t.Context(), t, t.Name(), "", nil, append([]string{"-f", compose}, args...)...)
	}

	for _, want := range []string{"run\n", "run\nrun\n"} {
		// Shorter than the job: the wait has a timeout of its own.
		_, stderr, err := runIC("up", "-d", "--timeout", "5s")
		require.NoError(t, err)
		assert.Contains(t, stderr, "is not restarted on failure")

		seen, _, err := runIC("exec", "-T", "web", "cat", "/seen")
		require.NoError(t, err)
		assert.Equal(t, want, seen)

		_, _, err = runIC("stop")
		require.NoError(t, err)
	}
}

// TestE2EJobNotCompleted pins that a job that does not stop fails the up after
// --dependency-timeout, and that --no-deps does not wait for it.
func TestE2EJobNotCompleted(t *testing.T) {
	t.Parallel()
	testlib.SkipE2E(t)

	dir := testlib.WriteTempFiles(t, map[string]string{
		"compose.yaml": `services:
  job:
    image: docker.io/alpine:latest
    entrypoint: ["sh"]
  web:
    image: docker.io/alpine:latest
    entrypoint: ["sh"]
    depends_on:
      job: {condition: service_completed_successfully}
`,
	})
	compose := filepath.Join(dir, "compose.yaml")
	testlib.CleanupCompose(t, t.Name(), "-f", compose, "down", "--volumes", "--project")

	_, _, err := testlib.RunComposeStderr(t.Context(), t, t.Name(), "", nil, "-f", compose, "up", "-d", "--dependency-timeout", "2s")
	require.ErrorContains(t, err, "failed to wait for the dependency")

	_, _, err = testlib.RunComposeStderr(t.Context(), t, t.Name(), "", nil, "-f", compose, "up", "-d", "--no-deps", "web")
	require.NoError(t, err)
}

// TestE2EJobRestartAlways pins that a job that never completes is refused
// before anything is created, while down still works on the file.
func TestE2EJobRestartAlways(t *testing.T) {
	t.Parallel()
	testlib.SkipE2E(t)

	dir := testlib.WriteTempFiles(t, map[string]string{
		"compose.yaml": `services:
  job:
    image: docker.io/alpine:latest
    restart: always
    entrypoint: ["true"]
  web:
    image: docker.io/alpine:latest
    entrypoint: ["sh"]
    depends_on:
      job: {condition: service_completed_successfully}
`,
	})
	compose := filepath.Join(dir, "compose.yaml")

	testlib.CleanupCompose(t, t.Name(), "-f", compose, "down", "--project")

	_, _, err := testlib.RunComposeStderr(t.Context(), t, t.Name(), "", nil, "-f", compose, "up", "-d")
	require.ErrorContains(t, err, "never completes with restart policy")

	gc, err := client.NewTestClient(t.Context())
	require.NoError(t, err)
	require.NoError(t, gc.Connect())
	conn, err := gc.Connection()
	require.NoError(t, err)
	_, _, err = conn.GetProject(t.Context(), client.SanitizeProjectName(testlib.ProjectName(t.Name())))
	require.Error(t, err, "up must fail before it creates anything")
}
