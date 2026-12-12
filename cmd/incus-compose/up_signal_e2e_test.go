package main

import (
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
// This is the behaviour fix for #296.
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
	require.NoError(t, upCmd.Start())

	// Give it time to attach to the log stream.
	time.Sleep(3 * time.Second)

	// Send SIGINT (Ctrl-C) to the process.
	require.NoError(t, upCmd.Process.Signal(syscall.SIGINT))

	// Wait for the process to exit.
	_ = upCmd.Wait()

	// The instances should still exist (stopped, not deleted).
	out, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "ps", "--quiet")
	require.NoError(t, err)

	instances := strings.TrimSpace(out)
	assert.NotEmpty(t, instances, "instances should still exist after Ctrl-C (stopped, not deleted)")

	// A subsequent `up` should restart the existing instances, not recreate from scratch.
	_, err = testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "up", "--detach", "--no-healthd")
	require.NoError(t, err)
}
