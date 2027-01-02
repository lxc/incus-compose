package testlib

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/lxc/incus-compose/client"
)

// The environment a stage runs in. `just test-local` and `just test-e2e` set one
// each; `just test` sets neither, which is what makes it the middle stage.
// `just test-e2e-detailed` sets EnvE2E and EnvE2EDetailed.
const (
	EnvLocal       = "INCUS_COMPOSE_TEST_LOCAL"
	EnvE2E         = "INCUS_COMPOSE_TEST_E2E"
	EnvE2EDetailed = "INCUS_COMPOSE_TEST_E2E_DETAILED"
	EnvExamples    = "INCUS_COMPOSE_TEST_EXAMPLES"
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

// SkipE2EDetailed skips an end-to-end test that is too slow for every day and
// runs before a release.
func SkipE2EDetailed(t *testing.T) {
	t.Helper()

	SkipE2E(t)

	if os.Getenv(EnvE2EDetailed) == "" {
		t.Skip("detailed end-to-end test: set " + EnvE2EDetailed + "=1, or run `just test-e2e-detailed`")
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

// SkipNoSourceDateEpoch skips a test that expects an unchanged build to keep its
// digest: Podman before 5.6.0 and Buildah before 1.41.0 cannot. An empty builder
// means the one `up` picks.
func SkipNoSourceDateEpoch(t *testing.T, builder string) {
	t.Helper()

	if builder == "" {
		builder = os.Getenv("INCUS_COMPOSE_UP_BUILDER")
	}

	candidates := []string{builder}
	if builder == "" {
		candidates = []string{"buildah", "podman", "docker"}
	}

	for _, name := range candidates {
		path, err := exec.LookPath(name)
		if err != nil {
			continue
		}

		if filepath.Base(path) == "docker" {
			return
		}

		out, err := exec.CommandContext(t.Context(), path, "build", "--help").Output() //nolint:gosec
		if err != nil || !strings.Contains(string(out), "--source-date-epoch") {
			t.Skipf("%s has no --source-date-epoch: needs Podman 5.6.0 or Buildah 1.41.0", path)
		}

		return
	}

	t.Skipf("no container builder found, tried %s", strings.Join(candidates, ", "))
}
