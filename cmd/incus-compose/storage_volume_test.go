package main

import (
	"path/filepath"
	"testing"

	incusApi "github.com/lxc/incus/v7/shared/api"
	"github.com/stretchr/testify/require"

	"github.com/lxc/incus-compose/client"
	"github.com/lxc/incus-compose/internal/testlib"
)

// TestE2EVolumeName pins the compose `name:` on a volume, which used to be
// dropped for managed volumes: `name: photos` is created as vol-photos instead
// of vol-named, and an external volume is used under the name as written.
func TestE2EVolumeName(t *testing.T) {
	t.Parallel()
	testlib.SkipE2E(t)

	ctx := t.Context()
	pn := t.Name()
	dir := testlib.WriteTempFiles(t, map[string]string{
		"compose.yaml": `services:
  app:
    image: docker.io/alpine:edge
    x-incus:
      oci.entrypoint: sh
    volumes:
      - named:/named
      - kept:/kept

volumes:
  named:
    name: photos
  kept:
    external: true
    name: family-photos
`})
	compose := filepath.Join(dir, "compose.yaml")

	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	// The external volume has to be there before up, so the project it lives in
	// is created first.
	c := projectClient(ctx, t, pn, client.EnsureProjectWithCreate())

	conn, err := c.Connection()
	require.NoError(t, err)

	pool := c.Config().DefaultStoragePool

	err = conn.CreateStoragePoolVolume(ctx, c.IncusProject(), pool, incusApi.StorageVolumesPost{
		Name: "family-photos",
		Type: "custom",
	}, nil)
	require.NoError(t, err)

	_, err = testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "up", "--detach", "--no-healthd")
	require.NoError(t, err)

	exists := func(name string) error {
		_, _, err := conn.GetStoragePoolVolume(ctx, c.IncusProject(), pool, "custom", name, nil)

		return err
	}

	require.NoError(t, exists("vol-photos"), "the managed volume was not created under its name:")
	require.Error(t, exists("vol-named"), "the managed volume is still named after its key")
	require.NoError(t, exists("family-photos"), "the external volume is not used under its name:")
}
