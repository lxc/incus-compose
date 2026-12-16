package main

import (
	"bytes"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lxc/incus-compose/internal/testlib"
)

// TestE2EUpCtrlCStopsNotDeletes verifies that interrupting an attached
// `up` with SIGINT (Ctrl-C) stops the instances instead of deleting them.
// This is the behavior fix for #296.
func TestE2EUpCtrlCStopsNotDeletes(t *testing.T) {
	t.Parallel()
	testlib.SkipE2E(t)

	ctx := t.Context()
	pn := t.Name()
	compose := testlib.Fixture(t, "simple", "compose.yaml")

	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	// Start detached first to create instances.
	_, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "up", "--detach", "--no-healthd")
	require.NoError(t, err)

	// Now start attached (without --detach) in the background.
	upCmd := exec.CommandContext(ctx, testlib.ComposeBin(t),
		testlib.Args(pn, "-f", compose, "up", "--no-healthd")...)
	upCmd.Dir = testlib.RepoRoot(t)
	var upOut bytes.Buffer
	upCmd.Stdout = &upOut
	upCmd.Stderr = &upOut
	require.NoError(t, upCmd.Start())

	// Give it time to attach to the log stream.
	time.Sleep(3 * time.Second)

	// Send SIGINT (Ctrl-C) to the process.
	require.NoError(t, upCmd.Process.Signal(syscall.SIGINT))

	// Wait for the process to exit.
	_ = upCmd.Wait()
	t.Log(upOut.String())

	// The instances should still exist (stopped, not deleted).
	out, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "ps", "--all", "--quiet")
	require.NoError(t, err)

	instances := strings.TrimSpace(out)
	assert.NotEmpty(t, instances, "instances should still exist after Ctrl-C (stopped, not deleted)")

	// A subsequent `up` should restart the existing instances, not recreate from scratch.
	_, err = testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "up", "--detach", "--no-healthd")
	require.NoError(t, err)
}

// TestE2EUpCtrlCStopsScaledInstances verifies that the Ctrl-C stop keeps the
// invocation's --scale in scope: the replicas the run created are stopped, not
// reconciled away as surplus.
func TestE2EUpCtrlCStopsScaledInstances(t *testing.T) {
	t.Parallel()
	testlib.SkipE2E(t)

	ctx := t.Context()
	pn := t.Name()
	compose := testlib.Fixture(t, "simple", "compose.yaml")

	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	// Start detached first to create the scaled instances.
	_, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "up", "--detach", "--scale=web=3", "--no-healthd")
	require.NoError(t, err)

	// Now start attached (without --detach) in the background. --no-dns keeps
	// the DNS phase from reconciling the replicas down behind the ensure
	// phase's back: it builds resources without this invocation's --scale.
	upCmd := exec.CommandContext(ctx, testlib.ComposeBin(t),
		testlib.Args(pn, "-f", compose, "up", "--scale=web=3", "--no-dns", "--no-healthd")...)
	upCmd.Dir = testlib.RepoRoot(t)
	var upOut bytes.Buffer
	upCmd.Stdout = &upOut
	upCmd.Stderr = &upOut
	require.NoError(t, upCmd.Start())

	// Give it time to attach to the log stream.
	time.Sleep(3 * time.Second)

	// Send SIGINT (Ctrl-C) to the process.
	require.NoError(t, upCmd.Process.Signal(syscall.SIGINT))

	// Wait for the process to exit.
	_ = upCmd.Wait()
	t.Log(upOut.String())

	// All three replicas should still exist (stopped, not deleted as surplus).
	// Count them through the incus passthrough: `ps` runs an ensure pass that
	// would reconcile the replicas it does not know about down to one.
	out, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "incus", "list", "--format", "csv")
	require.NoError(t, err)

	replicas := 0
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if strings.HasPrefix(line, "web-") {
			replicas++
		}
	}

	assert.Equal(t, 3, replicas, "all scaled replicas should still exist after Ctrl-C (stopped, not deleted)")
}
