package testlib_test

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lxc/incus-compose/internal/testlib"
)

// ran reports whether the body carried on past the guard. A skip unwinds its own
// goroutine, so reaching the next line is the only observable outcome.
func ran(t *testing.T, guard func(*testing.T)) bool {
	t.Helper()

	reached := false

	t.Run("probe", func(t *testing.T) {
		guard(t)

		reached = true
	})

	return reached
}

// TestStageNames pins the literals: the other half of the contract is in
// just/test.just, which no Go test can read.
func TestStageNames(t *testing.T) {
	assert.Equal(t, "INCUS_COMPOSE_TEST_LOCAL", testlib.EnvLocal,
		"just/test.just sets this on test-local")
	assert.Equal(t, "INCUS_COMPOSE_TEST_E2E", testlib.EnvE2E,
		"just/test.just sets this on test-e2e")
	assert.Equal(t, "INCUS_COMPOSE_TEST_E2E_DETAILED", testlib.EnvE2EDetailed,
		"just/test.just sets this on test-e2e-detailed")
}

// TestSkipLocal: a daemon test skips in the stage with no daemon, runs elsewhere.
func TestSkipLocal(t *testing.T) {
	t.Run("skips in the local stage", func(t *testing.T) {
		t.Setenv(testlib.EnvLocal, "1")
		assert.False(t, ran(t, testlib.SkipLocal))
	})

	t.Run("runs when nothing is set", func(t *testing.T) {
		t.Setenv(testlib.EnvLocal, "")
		assert.True(t, ran(t, testlib.SkipLocal))
	})

	t.Run("runs in the e2e stage", func(t *testing.T) {
		t.Setenv(testlib.EnvLocal, "")
		t.Setenv(testlib.EnvE2E, "1")
		assert.True(t, ran(t, testlib.SkipLocal))
	})
}

// TestSkipE2E: the opposite polarity, an e2e test runs only when asked for.
func TestSkipE2E(t *testing.T) {
	t.Run("skips when nothing is set", func(t *testing.T) {
		t.Setenv(testlib.EnvE2E, "")
		assert.False(t, ran(t, testlib.SkipE2E))
	})

	t.Run("skips in the local stage", func(t *testing.T) {
		t.Setenv(testlib.EnvLocal, "1")
		t.Setenv(testlib.EnvE2E, "")
		assert.False(t, ran(t, testlib.SkipE2E))
	})

	t.Run("runs in the e2e stage", func(t *testing.T) {
		t.Setenv(testlib.EnvLocal, "")
		t.Setenv(testlib.EnvE2E, "1")
		assert.True(t, ran(t, testlib.SkipE2E))
	})
}

// TestSkipE2EDetailed: a detailed test needs its own stage on top of the e2e one.
func TestSkipE2EDetailed(t *testing.T) {
	t.Setenv(testlib.EnvLocal, "")

	t.Run("skips in the e2e stage", func(t *testing.T) {
		t.Setenv(testlib.EnvE2E, "1")
		t.Setenv(testlib.EnvE2EDetailed, "")
		assert.False(t, ran(t, testlib.SkipE2EDetailed))
	})

	t.Run("skips without the e2e stage", func(t *testing.T) {
		t.Setenv(testlib.EnvE2E, "")
		t.Setenv(testlib.EnvE2EDetailed, "1")
		assert.False(t, ran(t, testlib.SkipE2EDetailed))
	})

	t.Run("runs in the detailed stage", func(t *testing.T) {
		t.Setenv(testlib.EnvE2E, "1")
		t.Setenv(testlib.EnvE2EDetailed, "1")
		assert.True(t, ran(t, testlib.SkipE2EDetailed))
	})
}

func TestSkipNoSourceDateEpoch(t *testing.T) {
	const supported, unsupported = "--source-date-epoch seconds", "--timestamp int"

	for _, tt := range []struct {
		name     string
		builders map[string]string
		env      string
		builder  string
		want     bool
	}{
		{name: "podman with the flag runs", builders: map[string]string{"podman": supported}, builder: "podman", want: true},
		{name: "podman without the flag skips", builders: map[string]string{"podman": unsupported}, builder: "podman"},
		{name: "a missing builder skips", builders: map[string]string{"docker": ""}, builder: "podman"},
		{name: "docker needs no flag", builders: map[string]string{"docker": ""}, want: true},
		{name: "buildah is picked before podman", builders: map[string]string{"buildah": unsupported, "podman": supported}},
		{name: "the environment picks the builder", builders: map[string]string{"buildah": unsupported, "podman": supported}, env: "podman", want: true},
		{name: "no builder skips"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			for name, help := range tt.builders {
				script := fmt.Sprintf("#!/bin/sh\necho '%s'\n", help)
				require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(script), 0o755))
			}
			t.Setenv("PATH", dir)
			t.Setenv("INCUS_COMPOSE_UP_BUILDER", tt.env)

			assert.Equal(t, tt.want, ran(t, func(t *testing.T) { testlib.SkipNoSourceDateEpoch(t, tt.builder) }))
		})
	}
}
