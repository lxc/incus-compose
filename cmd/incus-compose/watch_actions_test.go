package main

import (
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lxc/incus-compose/client"
	"github.com/lxc/incus-compose/internal/testlib"
	"github.com/lxc/incus-compose/project"
)

func TestWatchSeedVolumesContinueAfterError(t *testing.T) {
	testlib.SkipLocal(t)

	ctx := t.Context()
	pn := t.Name()
	dir := testlib.WriteTempFiles(t, map[string]string{
		"compose.yaml": `services:
  a:
    image: docker.io/library/busybox:glibc
    volumes:
      - type: bind
        source: ./a
        target: /seed
        x-incus-compose:
          seed: true
  b:
    image: docker.io/library/busybox:glibc
    volumes:
      - type: bind
        source: ./b
        target: /seed
        x-incus-compose:
          seed: true
`,
		"a/seed.txt": "a\n",
		"b/seed.txt": "one\n",
	})
	compose := filepath.Join(dir, "compose.yaml")
	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")
	_, err := testlib.RunCompose(ctx, t, pn, "", nil,
		"-f", compose, "up", "--detach", "--no-start", "--no-healthd", "--no-dns")
	require.NoError(t, err)
	_, err = testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "incus", "delete", "a-1")
	require.NoError(t, err)

	p, err := project.New().Load(ctx, project.LoadFiles([]string{compose}))
	require.NoError(t, err)
	c := projectClient(ctx, t, pn)
	defer func() { _ = c.Done() }()
	resources, err := p.Resources(ctx, c)
	require.NoError(t, err)
	volumeFor := func(service, source string) *client.StorageVolume {
		t.Helper()
		for _, resource := range resources[service] {
			volume, ok := resource.(*client.StorageVolume)
			if ok && filepath.Clean(volume.Config.HostPath) == filepath.Clean(source) {
				return volume
			}
		}
		t.Fatalf("no seed volume for %s", service)
		return nil
	}
	volumeA := volumeFor("a", filepath.Join(dir, "a"))
	volumeB := volumeFor("b", filepath.Join(dir, "b"))
	require.NoError(t, volumeA.Ensure(ctx))
	require.NoError(t, volumeA.Delete(ctx))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "b", "seed.txt"), []byte("two\n"), 0o600))

	names := map[string]bool{volumeA.Name(): true, volumeB.Name(): true}
	err = ensureWatchSeedVolumes(ctx, p, c, names, watchArgs{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), volumeA.IncusName())
	assert.NotContains(t, err.Error(), volumeB.IncusName())

	sftpConn, err := volumeB.SFTP(ctx)
	require.NoError(t, err)
	defer func() { _ = sftpConn.Close() }()
	file, err := sftpConn.Open("/seed.txt")
	require.NoError(t, err)
	defer func() { _ = file.Close() }()
	content, err := io.ReadAll(file)
	require.NoError(t, err)
	assert.Equal(t, "two\n", string(content), "the later volume must still be reseeded")
}
