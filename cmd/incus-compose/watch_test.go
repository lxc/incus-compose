package main

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lxc/incus-compose/client"
)

func TestWatchCommandFlags(t *testing.T) {
	t.Parallel()

	names := map[string]bool{}
	for _, flag := range newWatchCommand(&globalFlags{}).Flags {
		for _, name := range flag.Names() {
			names[name] = true
		}
	}
	for _, name := range []string{"no-up", "quiet", "q", "timeout", "dependency-timeout", "scale", "pull", "builder"} {
		assert.True(t, names[name], name)
	}

	upNames := map[string]bool{}
	for _, flag := range newUpCommand(&globalFlags{}).Flags {
		for _, name := range flag.Names() {
			upNames[name] = true
		}
	}
	assert.True(t, upNames["watch"])
	assert.True(t, upNames["w"])
	assert.True(t, upNames["quiet-build"])
}

func TestRootHasWatchCommand(t *testing.T) {
	t.Parallel()

	for _, command := range newRootCommand().Commands {
		for _, name := range command.Names() {
			if name == "watch" {
				return
			}
		}
	}
	t.Fatal("watch command is not registered")
}

func TestWatchArgsFromUp(t *testing.T) {
	t.Parallel()

	writer := &bytes.Buffer{}
	args := watchArgsFromUp(upArgs{
		Services:          []string{"web"},
		Scale:             map[string]int{"web": 2},
		Timeout:           time.Minute,
		DependencyTimeout: 2 * time.Minute,
		Workers:           3,
		Debug:             true,
		QuietBuild:        true,
		Builder:           "podman",
		PullMode:          client.PullAlways,
		ErrWriter:         writer,
	})
	assert.Equal(t, []string{"web"}, args.Services)
	assert.Equal(t, map[string]int{"web": 2}, args.Scale)
	assert.Equal(t, time.Minute, args.Timeout)
	assert.Equal(t, 2*time.Minute, args.DependencyTimeout)
	assert.Equal(t, 3, args.Workers)
	assert.True(t, args.Debug)
	assert.True(t, args.Quiet)
	assert.Equal(t, "podman", args.Builder)
	assert.Equal(t, client.PullAlways, args.Pull)
	assert.Same(t, writer, args.Writer)
}

func TestParsePullMode(t *testing.T) {
	t.Parallel()

	assert.Equal(t, client.PullAlways, parsePullMode("always"))
	assert.Equal(t, client.PullAlways, parsePullMode("refresh"))
	assert.Equal(t, client.PullNever, parsePullMode("never"))
	assert.Equal(t, client.PullMissing, parsePullMode("missing"))
	assert.Equal(t, client.PullMissing, parsePullMode("policy"))
	assert.Equal(t, client.PullMissing, parsePullMode("unknown"))
}

func TestWaitWatchBackoff(t *testing.T) {
	start := time.Now()
	require.NoError(t, waitWatchBackoff(t.Context(), 10*time.Millisecond))
	assert.GreaterOrEqual(t, time.Since(start), 10*time.Millisecond)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	require.ErrorIs(t, waitWatchBackoff(ctx, time.Hour), context.Canceled)
}
