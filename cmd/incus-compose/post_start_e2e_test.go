package main

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lxc/incus-compose/internal/testlib"
)

// TestE2EPostStartUser verifies that a post_start hook runs as the user it
// names, `0` and `root:wheel` included, the way a service's own `user:` does.
func TestE2EPostStartUser(t *testing.T) {
	t.Parallel()
	testlib.SkipE2E(t)

	ctx := t.Context()
	pn := t.Name()

	dir := testlib.WriteTempFiles(t, map[string]string{
		"compose.yaml": `services:
  web:
    image: docker.io/alpine:edge
    x-incus:
      oci.entrypoint: sh
    post_start:
      - command: ["sh", "-c", "id > /tmp/by-name-group"]
        user: "root:wheel"
  app:
    image: docker.io/alpine:edge
    user: "1000:1000"
    x-incus:
      oci.entrypoint: sh
    post_start:
      - command: ["sh", "-c", "id > /tmp/by-uid"]
        user: "0"
`,
	})

	compose := filepath.Join(dir, "compose.yaml")
	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	_, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "up", "--detach")
	require.NoError(t, err)

	stdout, err := testlib.RunCompose(ctx, t, pn, "", nil,
		"-f", compose, "exec", "--no-tty", "web", "--", "cat", "/tmp/by-name-group")
	require.NoError(t, err)
	assert.Equal(t, "uid=0(root) gid=10(wheel)", stdout[:len("uid=0(root) gid=10(wheel)")])

	stdout, err = testlib.RunCompose(ctx, t, pn, "", nil,
		"-f", compose, "exec", "--no-tty", "app", "--", "cat", "/tmp/by-uid")
	require.NoError(t, err)
	assert.Equal(t, "uid=0(root) gid=0(root)", stdout[:len("uid=0(root) gid=0(root)")])
}
