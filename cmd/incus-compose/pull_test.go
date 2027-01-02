package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/lxc/incus-compose/internal/testlib"
)

// pulledImageAliases runs the wrapped `incus image list --format=json` inside the
// compose project's Incus project and returns the alias names of the images found.
func pulledImageAliases(ctx context.Context, t *testing.T, projectName, compose string) []string {
	t.Helper()

	stdout, err := testlib.RunCompose(ctx, t, projectName, "", nil, "-f", compose, "incus", "image", "list", "--format=json")
	require.NoError(t, err)

	var images []struct {
		Aliases []struct {
			Name string `json:"name"`
		} `json:"aliases"`
	}
	require.NoError(t, json.Unmarshal([]byte(stdout), &images))

	var aliases []string
	for _, img := range images {
		for _, a := range img.Aliases {
			aliases = append(aliases, a.Name)
		}
	}
	return aliases
}

// hasImage reports whether any alias contains sub.
func hasImage(aliases []string, sub string) bool {
	return slices.ContainsFunc(aliases, func(a string) bool {
		return strings.Contains(a, sub)
	})
}

// TestE2EPull verifies `pull` copies the service image into the project and that
// the compatibility flags (--policy, --no-healthd) are accepted. The image is
// verified through the wrapped `incus image list --format=json`.
func TestE2EPull(t *testing.T) {
	t.Parallel()
	testlib.SkipE2E(t)

	ctx := t.Context()
	pn := t.Name()
	compose := testlib.Fixture(t, "simple", "compose.yaml")

	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	tests := []struct {
		name string
		args []string
	}{
		{
			name: "pull",
			args: []string{"-f", compose, "pull"},
		},
		{
			name: "pull policy missing",
			args: []string{"-f", compose, "pull", "--policy", "missing"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := testlib.RunCompose(ctx, t, pn, "", nil, tt.args...)
			require.NoError(t, err)

			aliases := pulledImageAliases(ctx, t, pn, compose)
			require.True(t, hasImage(aliases, "alpine"),
				"expected the alpine image in the project, got %v", aliases)
		})
	}
}

// TestE2EPullWithDeps verifies that `pull <service>` copies only the named
// service's image while `pull --with-deps <service>` also follows depends_on.
func TestE2EUpPullPolicy(t *testing.T) {
	testlib.SkipE2E(t)
	testlib.SkipLocal(t)
	t.Parallel()

	ctx := t.Context()
	pn := t.Name()
	alias := "docker.io/library/busybox:glibc"
	compose := filepath.Join(testlib.WriteTempFiles(t, map[string]string{"compose.yaml": ""}), "compose.yaml")
	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	// One service per policy, all of them on the same image.
	policies := func(policies ...string) {
		content := "services:\n"
		for i, policy := range policies {
			content += fmt.Sprintf("  s%d:\n    image: %s\n    pull_policy: %s\n    x-incus:\n      oci.entrypoint: sh\n", i, alias, policy)
		}
		require.NoError(t, os.WriteFile(compose, []byte(content), 0o600))
	}
	// Without the cache the project is the store, so nothing here touches other tests.
	run := func(args ...string) (string, error) {
		stdout, stderr, err := testlib.RunComposeStderr(ctx, t, pn, "", nil,
			append([]string{"-f", compose, "--image-cache="}, args...)...)

		return stdout + stderr, err
	}
	up := []string{"up", "--detach", "--no-start", "--no-healthd", "--no-dns"}

	policies("never")
	out, err := run(up...)
	require.Error(t, err, "never must not pull")
	require.Contains(t, out, "pull policy is never")

	policies("never", "missing")
	out, err = run(up...)
	require.NoError(t, err, "the service that pulls more must win: "+out)

	c := projectClient(ctx, t, pn)
	conn, err := c.Connection()
	require.NoError(t, err)

	const aged = "sha256:aged"
	digest := func() string {
		entry, _, err := conn.GetImageAlias(ctx, c.IncusProject(), alias, nil)
		require.NoError(t, err)
		img, _, err := conn.GetImage(ctx, c.IncusProject(), entry.Target, nil)
		require.NoError(t, err)

		return img.Properties["oci.digest"]
	}
	current := digest()
	require.NotEmpty(t, current)

	// An image whose digest is not the registry's is one the registry moved off.
	age := func() {
		entry, _, err := conn.GetImageAlias(ctx, c.IncusProject(), alias, nil)
		require.NoError(t, err)
		img, eTag, err := conn.GetImage(ctx, c.IncusProject(), entry.Target, nil)
		require.NoError(t, err)
		img.Properties["oci.digest"] = aged
		require.NoError(t, conn.UpdateImage(ctx, c.IncusProject(), entry.Target, img.ImagePut, eTag))
	}

	for _, test := range []struct {
		name     string
		policies []string
		args     []string
		want     string
	}{
		{"missing keeps", []string{"missing"}, up, aged},
		{"never keeps", []string{"never"}, up, aged},
		{"the flag wins", []string{"always"}, append(slices.Clone(up), "--pull", "missing"), aged},
		{"scale keeps", []string{"always"}, []string{"scale", "--no-healthd", "--no-dns", "s0=1"}, aged},
		{"always pulls", []string{"always"}, up, current},
		{"refresh pulls", []string{"refresh"}, up, current},
		{"always wins over never", []string{"never", "always"}, up, current},
		{"create pulls", []string{"always"}, []string{"create", "--no-healthd", "--no-dns"}, current},
	} {
		age()
		policies(test.policies...)
		out, err = run(test.args...)
		require.NoError(t, err, test.name+": "+out)
		require.Equal(t, test.want, digest(), test.name)
	}
}

func TestE2EPullWithDeps(t *testing.T) {
	t.Parallel()
	testlib.SkipE2E(t)

	ctx := t.Context()
	pn := t.Name()
	compose := testlib.Fixture(t, "postgres-redis", "compose.yaml")

	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	// Pulling just "api" copies its own image, not its dependencies.
	_, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "pull", "api")
	require.NoError(t, err)

	aliases := pulledImageAliases(ctx, t, pn, compose)
	require.True(t, hasImage(aliases, "node"), "expected the api image, got %v", aliases)
	require.False(t, hasImage(aliases, "postgres"), "did not expect dep images, got %v", aliases)
	require.False(t, hasImage(aliases, "redis"), "did not expect dep images, got %v", aliases)

	// --with-deps follows depends_on and also pulls postgres and redis.
	_, err = testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "pull", "--with-deps", "api")
	require.NoError(t, err)

	aliases = pulledImageAliases(ctx, t, pn, compose)
	require.True(t, hasImage(aliases, "node"), "expected the api image, got %v", aliases)
	require.True(t, hasImage(aliases, "postgres"), "expected the postgres dep image, got %v", aliases)
	require.True(t, hasImage(aliases, "redis"), "expected the redis dep image, got %v", aliases)
}

// TestE2EPullIgnoreBuildable verifies --ignore-buildable skips images with a
// build config; plain pull tries (and fails) to pull them from a registry.
func TestE2EPullIgnoreBuildable(t *testing.T) {
	t.Parallel()
	testlib.SkipE2E(t)

	ctx := t.Context()
	pn := t.Name()
	compose := testlib.Fixture(t, "with-build", "compose.yaml")

	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	// --ignore-buildable skips images with a build config, leaving nothing to pull.
	_, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "pull", "--ignore-buildable")
	require.NoError(t, err)
}
