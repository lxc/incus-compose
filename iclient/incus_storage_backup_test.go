package iclient

import (
	"bytes"
	"io"
	"testing"

	"github.com/lxc/incus/v7/shared/api"
	"github.com/stretchr/testify/require"
)

// TestIncusVolumeBackup: a volume's tarball comes with its size, which progress
// is measured against, and makes a new volume with the same config.
func TestIncusVolumeBackup(t *testing.T) {
	skipLocal(t)
	t.Parallel()

	ctx := t.Context()
	conn := testConnection(t)

	pools, err := conn.GetStoragePoolNames(ctx)
	require.NoError(t, err)
	require.NotEmpty(t, pools, "the server has no storage pool")

	pool := pools[0]
	project := testProject(t, conn, "iclient-volume-backup")

	err = conn.CreateStoragePoolVolume(ctx, project, pool, api.StorageVolumesPost{
		Name:             "source",
		Type:             "custom",
		ContentType:      "filesystem",
		StorageVolumePut: api.StorageVolumePut{Config: map[string]string{"user.kept": "yes"}},
	}, nil)
	require.NoError(t, err)

	updates, err := conn.CreateStoragePoolVolumeBackup(ctx, project, pool, "source", api.StorageVolumeBackupsPost{
		Name:                 "export",
		VolumeOnly:           true,
		CompressionAlgorithm: "gzip",
	})
	require.NoError(t, err)
	waitOperation(t, updates)

	file, size, err := conn.GetStoragePoolVolumeBackupFile(ctx, project, pool, "source", "export")
	require.NoError(t, err)

	tarball, err := io.ReadAll(file)
	require.NoError(t, err)
	require.NoError(t, file.Close())
	require.Equal(t, int64(len(tarball)), size)

	updates, err = conn.DeleteStoragePoolVolumeBackup(ctx, project, pool, "source", "export")
	require.NoError(t, err)
	waitOperation(t, updates)

	updates, err = conn.CreateStoragePoolVolumeFromBackup(ctx, project, pool, "restored", bytes.NewReader(tarball), nil)
	require.NoError(t, err)
	waitOperation(t, updates)

	restored, _, err := conn.GetStoragePoolVolume(ctx, project, pool, "custom", "restored", nil)
	require.NoError(t, err)
	require.Equal(t, "yes", restored.Config["user.kept"])
}
