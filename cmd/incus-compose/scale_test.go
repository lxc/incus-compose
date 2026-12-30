package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lxc/incus-compose/internal/testlib"
)

// TestE2EScale scales a service both ways and pins what happens to the
// services around it: a linked one goes back to the file's count unless
// --no-deps, an unrelated one is never created.
func TestE2EScale(t *testing.T) {
	t.Parallel()
	testlib.SkipE2E(t)
	testlib.SkipLocalStorageCluster(t)

	ctx := t.Context()
	pn := t.Name()
	dir := testlib.WriteTempFiles(t, map[string]string{
		"compose.yaml": `services:
  db:
    image: docker.io/alpine:edge
    x-incus:
      oci.entrypoint: sh
  web:
    image: docker.io/alpine:edge
    depends_on:
      - db
    x-incus:
      oci.entrypoint: sh
  other:
    image: docker.io/alpine:edge
    x-incus:
      oci.entrypoint: sh
`})

	testlib.CleanupCompose(t, pn, "--project-directory", dir, "down", "--project")

	_, err := testlib.RunCompose(ctx, t, pn, dir, nil, "up", "--detach", "--no-dns", "--no-healthd", "--scale", "db=2", "web")
	require.NoError(t, err)

	c := projectClient(ctx, t, pn)

	tests := []struct {
		name string
		args []string
		want []string
		gone []string
	}{
		{
			name: "up without linked services",
			args: []string{"--no-deps", "web=3"},
			want: []string{"web-1", "web-2", "web-3", "db-1", "db-2"},
			gone: []string{"other-1"},
		},
		{
			name: "down with linked services",
			args: []string{"web=1"},
			want: []string{"web-1", "db-1"},
			gone: []string{"web-2", "web-3", "db-2", "other-1"},
		},
		{
			name: "several services, one to zero",
			args: []string{"web=0", "db=2"},
			want: []string{"db-1", "db-2"},
			gone: []string{"web-1", "other-1"},
		},
	}

	for _, tt := range tests {
		ok := t.Run(tt.name, func(t *testing.T) {
			args := append([]string{"scale", "--no-dns", "--no-healthd"}, tt.args...)
			_, err := testlib.RunCompose(ctx, t, pn, dir, nil, args...)
			require.NoError(t, err)

			for _, name := range tt.want {
				ok, err := c.InstanceExists(name)
				require.NoError(t, err)
				assert.True(t, ok, "%q should exist", name)
			}
			for _, name := range tt.gone {
				ok, err := c.InstanceExists(name)
				require.NoError(t, err)
				assert.False(t, ok, "%q should not exist", name)
			}
		})
		require.True(t, ok)
	}

	_, err = testlib.RunCompose(ctx, t, pn, dir, nil, "scale", "nope=2")
	require.ErrorContains(t, err, "nope")

	_, err = testlib.RunCompose(ctx, t, pn, dir, nil, "up", "--detach", "--no-dns", "--no-healthd", "--scale", "nope=2")
	require.ErrorContains(t, err, "nope")
}
