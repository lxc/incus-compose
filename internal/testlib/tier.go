package testlib

import (
	"os"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/lxc/incus-compose/client"
)

// The environment a stage runs in. `just test-local` and `just test-e2e` set one
// each; `just test` sets neither, which is what makes it the middle stage.
const (
	EnvLocal    = "INCUS_COMPOSE_TEST_LOCAL"
	EnvE2E      = "INCUS_COMPOSE_TEST_E2E"
	EnvExamples = "INCUS_COMPOSE_TEST_EXAMPLES"
)

// SkipLocal skips a test that needs a real Incus server.
func SkipLocal(t *testing.T) {
	t.Helper()

	if os.Getenv(EnvLocal) != "" {
		t.Skip("needs a real Incus: " + EnvLocal + " is set, run `just test`")
	}
}

// SkipE2E skips a slow test that stands up a fixture stack. Opposite polarity to
// SkipLocal: an end-to-end test runs only when asked for.
func SkipE2E(t *testing.T) {
	t.Helper()

	SkipLocal(t)

	if os.Getenv(EnvE2E) == "" {
		t.Skip("long end-to-end test: set " + EnvE2E + "=1, or run `just test-e2e`")
	}
}

// SkipExamples skips a test that brings up a project from examples/. Same
// polarity as SkipE2E.
func SkipExamples(t *testing.T) {
	t.Helper()

	if os.Getenv(EnvExamples) == "" {
		t.Skip("examples test: set " + EnvExamples + "=1, or run `just test-examples`")
	}
}

func SkipNoExtension(t *testing.T, extension, message string) {
	t.Helper()

	gc, err := client.NewTestClient(t.Context())
	require.NoError(t, err)
	c, err := gc.EnsureProject("default")
	require.NoError(t, err)

	if !c.Global().HasExtension(extension) {
		t.Skip(message)
	}
}

// SkipLocalStorageCluster skips a test that deploys multiple replicas when the
// target Incus is a cluster whose default storage pool is member-local. Only
// up wires allow-local-storage, so list, port, healthd up and every other
// command that resolves resources refuses such a stack there
// (project/placement.go), and member-local replicas make its assertions
// meaningless anyway.
func SkipLocalStorageCluster(t *testing.T) {
	t.Helper()

	gc, err := client.NewTestClient(t.Context())
	require.NoError(t, err)

	if !gc.IsClustered() {
		return
	}

	remote, err := gc.IsStoragePoolRemote("")
	require.NoError(t, err)
	if !remote {
		t.Skip("cluster with member-local storage: multi-replica stacks only deploy via up")
	}
}
