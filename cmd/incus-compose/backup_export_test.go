package main

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lxc/incus-compose/client"
	"github.com/lxc/incus-compose/iclient"
	"github.com/lxc/incus-compose/internal/testlib"
)

// backupCompose returns a runner for one project of the with-backup fixture,
// which is removed with its backups when the test ends.
func backupCompose(t *testing.T) func(args ...string) (string, error) {
	t.Helper()

	compose := testlib.Fixture(t, "with-backup", "compose.yaml")
	pn := t.Name()

	t.Cleanup(func() {
		_, err := testlib.RunCompose(context.Background(), t, pn, "", nil, "-f", compose, "down", "--project")
		if err != nil {
			t.Errorf("cleaning up project %s: %v", pn, err)
		}

		deleteBackupProject(context.Background(), t, pn)
	})

	return func(args ...string) (string, error) {
		return testlib.RunCompose(t.Context(), t, pn, "", nil, append([]string{"-f", compose}, args...)...)
	}
}

// assertNoExportVolumes checks that no temporary volume was left behind.
func assertNoExportVolumes(t *testing.T, bp *client.Client) {
	t.Helper()

	conn, err := bp.Connection()
	require.NoError(t, err)

	volumes, err := conn.GetStoragePoolVolumes(t.Context(), bp.IncusProject(), bp.Config().DefaultStoragePool, "custom", nil)
	require.NoError(t, err)

	for _, v := range volumes {
		assert.False(t, strings.HasPrefix(v.Name, "ic-export-"), "volume %s was left behind", v.Name)
	}
}

func volumeConfig(t *testing.T, c *client.Client, name string) map[string]string {
	t.Helper()

	conn, err := c.Connection()
	require.NoError(t, err)

	v, _, err := conn.GetStoragePoolVolume(t.Context(), c.IncusProject(), c.Config().DefaultStoragePool, "custom", name, nil)
	require.NoError(t, err)

	return v.Config
}

func TestE2EBackupExportKeepsStopped(t *testing.T) {
	testlib.SkipE2E(t)
	testlib.SkipLocal(t)
	t.Parallel()

	compose := filepath.Join(t.TempDir(), "compose.yaml")
	err := os.WriteFile(compose, []byte(`
services:
  app:
    image: docker.io/library/busybox:glibc
    entrypoint: ["sh"]
    volumes:
      - data:/data
  other:
    image: docker.io/library/busybox:glibc
    entrypoint: ["sh"]
volumes:
  data:
`), 0o600)
	require.NoError(t, err)

	ctx := t.Context()
	pn := t.Name()

	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")
	t.Cleanup(func() { deleteBackupProject(context.Background(), t, pn) })

	run := func(args ...string) {
		t.Helper()

		_, err := testlib.RunCompose(ctx, t, pn, "", nil, append([]string{"-f", compose}, args...)...)
		require.NoError(t, err)
	}

	run("up", "--detach")
	c := projectClient(ctx, t, pn)

	run("stop", "app")
	run("backup", "export", "-d", filepath.Join(t.TempDir(), "partial"))
	assert.Equal(t, "Stopped", instanceStatus(t, c, "app-1"), "a stopped service must stay stopped")
	assert.Equal(t, "Running", instanceStatus(t, c, "other-1"), "a running service must run again")

	run("stop")
	run("backup", "export", "-d", filepath.Join(t.TempDir(), "stopped"))
	assert.Equal(t, "Stopped", instanceStatus(t, c, "app-1"), "a stopped project must stay stopped")
	assert.Equal(t, "Stopped", instanceStatus(t, c, "other-1"), "a stopped project must stay stopped")
}

func TestE2EDetailedBackupExportRoundTrip(t *testing.T) {
	testlib.SkipE2EDetailed(t)
	testlib.SkipLocal(t)
	t.Parallel()

	run := backupCompose(t)
	ctx := t.Context()
	pn := t.Name()
	dir := filepath.Join(t.TempDir(), "export")

	_, err := run("up", "--detach")
	require.NoError(t, err)

	c := projectClient(ctx, t, pn)
	writeVolumeMarker(t, c, "vol-data", "exported")
	before := volumeConfig(t, c, "vol-data")

	_, err = run("backup", "export", "--images", "-d", dir)
	require.NoError(t, err)

	volumes, images, err := readBackupDir(dir)
	require.NoError(t, err)
	require.Len(t, volumes, 1)
	assert.Equal(t, "vol-data", volumes[0].Volume)

	images = slices.DeleteFunc(images, func(image backupImageFile) bool { return image.Global })
	require.Len(t, images, 1)
	assert.Equal(t, []string{"docker.io/library/busybox:glibc"}, images[0].Aliases)
	assert.Equal(t, "oci", images[0].Properties["type"])

	assert.Equal(t, "Running", instanceStatus(t, c, "app-1"), "the export must start the services again")

	bp := openBackupProject(ctx, t, pn)
	assert.Empty(t, readBackupManifest(t, bp), "the temporary backup must be gone")
	assertNoExportVolumes(t, bp)
	_ = bp.Done()

	_, err = run("backup", "export", "-d", dir)
	require.ErrorContains(t, err, "--overwrite")

	// Without --images, so the first export's image has to be gone again.
	_, err = run("backup", "export", "--overwrite", "-d", dir)
	require.NoError(t, err)
	volumes, images, err = readBackupDir(dir)
	require.NoError(t, err)
	assert.Len(t, volumes, 1)
	assert.Empty(t, images)

	_, err = run("backup", "export", "--overwrite", "--images", "-d", dir)
	require.NoError(t, err)
	assert.NoDirExists(t, filepath.Join(dir, ".incus-compose-export"))

	// What a new host looks like: neither project is there.
	_, err = run("down", "--project")
	require.NoError(t, err)
	deleteBackupProject(ctx, t, pn)

	gc, err := client.NewTestClient(ctx)
	require.NoError(t, err)
	require.NoError(t, gc.Connect())

	stdout, err := run("backup", "restore", "--dry-run", "-d", dir)
	require.NoError(t, err)
	assert.Contains(t, stdout, "vol-data")

	_, err = gc.EnsureProject(pn)
	require.ErrorIs(t, err, client.ErrNotFound, "a dry run must not create the project")

	stdout, err = run("backup", "restore", "-d", dir)
	require.NoError(t, err)
	assert.Contains(t, stdout, "Restored image docker.io/library/busybox:glibc")

	c = projectClient(ctx, t, pn)
	assert.Equal(t, "exported", readVolumeMarker(t, c, "vol-data"))
	after := volumeConfig(t, c, "vol-data")
	for _, key := range []string{"security.shifted", "initial.uid", "initial.gid"} {
		assert.Equal(t, before[key], after[key], key)
	}

	// Without a cache the project is the only place the image can come from.
	_, err = run("--image-cache=", "up", "--detach", "--pull", "never")
	require.NoError(t, err)
	assert.Equal(t, "Running", instanceStatus(t, c, "app-1"))
	assert.Equal(t, "exported", readVolumeMarker(t, c, "vol-data"))

	writeVolumeMarker(t, c, "vol-data", "written-later")

	_, err = run("backup", "restore", "--yes", "-d", dir)
	require.ErrorContains(t, err, "exist already")
	assert.Equal(t, "Running", instanceStatus(t, c, "app-1"))

	stdout, err = run("backup", "restore", "--down", "--yes", "-d", dir)
	require.NoError(t, err)
	assert.Contains(t, stdout, "Already have image docker.io/library/busybox:glibc")
	assert.Equal(t, "exported", readVolumeMarker(t, c, "vol-data"))

	exists, err := c.InstanceExists("app-1")
	require.NoError(t, err)
	assert.False(t, exists, "--down must remove the instances")
}

func TestE2EDetailedBackupExportNamed(t *testing.T) {
	testlib.SkipE2EDetailed(t)
	testlib.SkipLocal(t)
	t.Parallel()

	run := backupCompose(t)
	ctx := t.Context()
	pn := t.Name()
	dir := filepath.Join(t.TempDir(), "export")

	_, err := run("up", "--detach")
	require.NoError(t, err)

	c := projectClient(ctx, t, pn)
	writeVolumeMarker(t, c, "vol-data", "first")
	_, err = run("backup", "create", "--live", "--name", "first")
	require.NoError(t, err)

	writeVolumeMarker(t, c, "vol-data", "second")
	_, err = run("backup", "create", "--live", "--name", "second")
	require.NoError(t, err)

	_, err = run("backup", "export", "--name", "first", "--live", "-d", dir)
	require.ErrorContains(t, err, "--name")

	_, err = run("backup", "export", "--name", "first", "-d", dir)
	require.NoError(t, err)

	bp := openBackupProject(ctx, t, pn)
	defer func() { _ = bp.Done() }()
	assert.Len(t, readBackupManifest(t, bp), 2, "a named backup must survive its export")
	assertNoExportVolumes(t, bp)

	_, err = run("backup", "restore", "--down", "--yes", "-d", dir)
	require.NoError(t, err)
	assert.Equal(t, "first", readVolumeMarker(t, c, "vol-data"))
}

func TestE2EBackupExportFailureLeavesNoBackup(t *testing.T) {
	testlib.SkipE2E(t)
	testlib.SkipLocal(t)
	t.Parallel()

	run := backupCompose(t)
	ctx := t.Context()
	pn := t.Name()

	dir := filepath.Join(t.TempDir(), "export")

	_, err := run("up", "--detach")
	require.NoError(t, err)

	_, err = run("backup", "export", "-d", dir)
	require.NoError(t, err)
	exported, err := os.ReadFile(filepath.Join(dir, "volume-vol-data.meta.json"))
	require.NoError(t, err)

	// Incus still copies and snapshots here, but refuses to pack a volume.
	gc, err := client.NewTestClient(ctx)
	require.NoError(t, err)
	require.NoError(t, gc.Connect())
	err = gc.UpdateProjectConfig(pn+"-backup", map[string]string{"restricted": "true", "restricted.snapshots": "allow", "restricted.backups": "block"})
	require.NoError(t, err)

	_, err = run("backup", "export", "--overwrite", "-d", dir)
	require.ErrorContains(t, err, "Exporting the volumes")

	kept, err := os.ReadFile(filepath.Join(dir, "volume-vol-data.meta.json"))
	require.NoError(t, err)
	assert.Equal(t, string(exported), string(kept), "a failed export must keep the old one")
	_, _, err = readBackupDir(dir)
	require.NoError(t, err)

	c := projectClient(ctx, t, pn)
	assert.Equal(t, "Running", instanceStatus(t, c, "app-1"))

	bp := openBackupProject(ctx, t, pn)
	defer func() { _ = bp.Done() }()
	assert.Empty(t, readBackupManifest(t, bp))
	assertNoExportVolumes(t, bp)
	assertNoLockFile(t, bp)
}

func TestE2EDetailedBackupRestoreDown(t *testing.T) {
	testlib.SkipE2EDetailed(t)
	testlib.SkipLocal(t)
	t.Parallel()

	run := backupCompose(t)
	ctx := t.Context()
	pn := t.Name()

	_, err := run("up", "--detach")
	require.NoError(t, err)

	c := projectClient(ctx, t, pn)
	writeVolumeMarker(t, c, "vol-data", "backed-up")
	before := volumeConfig(t, c, "vol-data")

	_, err = run("backup", "create", "--live")
	require.NoError(t, err)
	writeVolumeMarker(t, c, "vol-data", "written-later")

	_, err = run("backup", "restore", "--down", "--yes", "--volume", "data")
	require.ErrorContains(t, err, "--down")

	// A damaged export must be noticed before anything is torn down.
	dir := t.TempDir()
	writeExportedVolume(t, dir, "vol-data", "content")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "volume-vol-data.tar.gz"), []byte("cut"), 0o600))
	_, err = run("backup", "restore", "--down", "--yes", "-d", dir)
	require.ErrorContains(t, err, "checksum")

	_, err = run("backup", "restore", "--down")
	require.ErrorContains(t, err, "pass --yes")

	stdout, err := run("backup", "restore", "--down", "--dry-run")
	require.NoError(t, err)
	assert.Contains(t, stdout, "vol-data")

	assert.Equal(t, "Running", instanceStatus(t, c, "app-1"))
	assert.Equal(t, "written-later", readVolumeMarker(t, c, "vol-data"))

	_, err = run("backup", "restore", "--down", "--yes")
	require.NoError(t, err)
	assert.Equal(t, "backed-up", readVolumeMarker(t, c, "vol-data"))

	after := volumeConfig(t, c, "vol-data")
	for _, key := range []string{"security.shifted", "initial.uid", "initial.gid"} {
		assert.Equal(t, before[key], after[key], key)
	}

	_, err = run("up", "--detach")
	require.NoError(t, err)
	assert.Equal(t, "backed-up", readVolumeMarker(t, c, "vol-data"))

	// Without its restore point a run must not cost the volumes.
	bp := openBackupProject(ctx, t, pn)
	defer func() { _ = bp.Done() }()
	conn, err := bp.Connection()
	require.NoError(t, err)

	_, err = run("backup", "create", "--live")
	require.NoError(t, err)
	entries := readBackupManifest(t, bp)
	broken := entries[len(entries)-1]
	mirror := broken.Volumes[0].Backup
	op, err := conn.DeleteStoragePoolVolumeSnapshot(ctx, bp.IncusProject(), mirror.Pool, "custom", mirror.Name, broken.Timestamp)
	require.NoError(t, err)
	_, err = iclient.WaitOperation(ctx, op)
	require.NoError(t, err)

	_, err = run("backup", "restore", "--down", "--yes", broken.Timestamp)
	require.ErrorContains(t, err, "Checking the backup")
	assert.Equal(t, "Running", instanceStatus(t, c, "app-1"))
	assert.Equal(t, "backed-up", readVolumeMarker(t, c, "vol-data"))

	_, err = run("backup", "delete", broken.Timestamp)
	require.NoError(t, err)

	// The backups outlive the project, so a restore can bring it back.
	_, err = run("down", "--project")
	require.NoError(t, err)

	_, err = run("backup", "restore")
	require.NoError(t, err)
	assert.Equal(t, "backed-up", readVolumeMarker(t, projectClient(ctx, t, pn), "vol-data"))
}

// TestE2EDetailedBackupExportSidecarImage: every sidecar and helper image goes along
// once, as the project's own only when the sidecar lives there.
func TestE2EDetailedBackupExportSidecarImage(t *testing.T) {
	testlib.SkipE2EDetailed(t)
	testlib.SkipLocal(t)

	for _, scope := range []string{"project", "global"} {
		t.Run(scope, func(t *testing.T) {
			compose := healthdScopeCompose(t)
			ctx := t.Context()
			pn := t.Name()
			dir := filepath.Join(t.TempDir(), "export")

			t.Cleanup(func() {
				_, err := testlib.RunCompose(context.Background(), t, pn, "", nil, "-f", compose, "down", "--project")
				if err != nil {
					t.Errorf("cleaning up project %s: %v", pn, err)
				}

				deleteBackupProject(context.Background(), t, testlib.ProjectName(pn))
			})

			_, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "up", "--detach", "--healthd-scope", scope)
			require.NoError(t, err)

			_, err = testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "backup", "export", "--live", "--images", "-d", dir)
			require.NoError(t, err)

			_, images, err := readBackupDir(dir)
			require.NoError(t, err)

			global := map[string][]bool{}
			for _, image := range images {
				for _, name := range []string{"ic-healthd", "ic-dns", "ic-sleep"} {
					if strings.Contains(strings.Join(image.Aliases, " "), name) {
						global[name] = append(global[name], image.Global)
					}
				}
			}
			assert.Equal(t, map[string][]bool{
				"ic-healthd": {scope == "global"},
				"ic-dns":     {true},
				"ic-sleep":   {true},
			}, global)
		})
	}
}

// TestE2EBackupSkipsSeededBindMounts: seeding turns a bind mount into a volume,
// whose data still belongs to the host directory.
func TestE2EBackupSkipsSeededBindMounts(t *testing.T) {
	testlib.SkipE2E(t)
	testlib.SkipLocal(t)
	t.Parallel()

	ctx := t.Context()
	pn := t.Name()
	projectDir := t.TempDir()
	compose := filepath.Join(projectDir, "compose.yaml")

	require.NoError(t, os.Mkdir(filepath.Join(projectDir, "seeded"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(projectDir, "seeded", "file"), []byte("host"), 0o644))
	require.NoError(t, os.WriteFile(compose, []byte(`services:
  app:
    image: docker.io/library/busybox:glibc
    entrypoint: sh
    tty: true
    volumes:
      - data:/data
      - type: bind
        source: ./seeded
        target: /seeded
        x-incus-compose:
          seed: true
volumes:
  data:
`), 0o600))

	t.Cleanup(func() {
		_, err := testlib.RunCompose(context.Background(), t, pn, "", nil, "-f", compose, "down", "--project")
		if err != nil {
			t.Errorf("cleaning up project %s: %v", pn, err)
		}

		deleteBackupProject(context.Background(), t, pn)
	})

	_, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "up", "--detach")
	require.NoError(t, err)

	_, err = testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "backup", "create", "--live")
	require.NoError(t, err)

	bp := openBackupProject(ctx, t, pn)
	defer func() { _ = bp.Done() }()
	entries := readBackupManifest(t, bp)
	require.Len(t, entries, 1)
	require.Len(t, entries[0].Volumes, 1)
	assert.Equal(t, "vol-data", entries[0].Volumes[0].Source.Name)

	_, err = testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "backup", "verify")
	require.NoError(t, err, "a seeded bind mount must not read as missing from the backup")
}
