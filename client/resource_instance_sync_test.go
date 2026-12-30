package client

import (
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestInstanceSync(t *testing.T) {
	t.Parallel()
	skipLocal(t)

	ctx := testContext(t)
	c := newRandomTestClient(t, "instance-sync-")
	imageResource, err := c.Resource(KindImage, "docker.io/library/busybox:glibc", &ImageConfig{})
	require.NoError(t, err)
	instanceResource, err := c.Resource(KindInstance, "app", &InstanceConfig{
		Image:      imageResource.Name(),
		Resources:  []Resource{imageResource},
		Extensions: map[string]string{"oci.entrypoint": "sh"},
		ConfigHash: "v1:old",
	})
	require.NoError(t, err)
	inst := instanceResource.(*Instance)

	err = inst.Sync(ctx, []InstanceSyncPath{{Source: "unused", Target: "/tmp/app.conf"}})
	require.ErrorIs(t, err, ErrNotEnsured)

	stack := NewStack(c)
	stack.Add(imageResource, instanceResource)
	require.NoError(t, stack.ForAction(ActionEnsure).Run(ctx, ActionEnsure, OptionCreate()))
	require.NoError(t, RunAction(ctx, inst, ActionStart, OptionNoHealthd()))

	conn, err := c.Connection()
	require.NoError(t, err)
	sftpConn, err := conn.GetInstanceFileSFTP(ctx, c.incusProject, inst.IncusName())
	require.NoError(t, err)
	defer func() { _ = sftpConn.Close() }()

	readFile := func(name string) string {
		t.Helper()
		file, err := sftpConn.Open(name)
		require.NoError(t, err)
		defer func() { _ = file.Close() }()
		content, err := io.ReadAll(file)
		require.NoError(t, err)
		return string(content)
	}

	source := t.TempDir()
	appConf := filepath.Join(source, "app.conf")
	require.NoError(t, os.WriteFile(appConf, []byte("one"), 0o640))
	require.NoError(t, os.Mkdir(filepath.Join(source, "nested"), 0o755))
	nestedFile := filepath.Join(source, "nested", "nested.txt")
	require.NoError(t, os.WriteFile(nestedFile, []byte("nested"), 0o644))
	if runtime.GOOS != "windows" {
		require.NoError(t, os.Symlink("app.conf", filepath.Join(source, "link")))
	}

	err = inst.Sync(ctx, []InstanceSyncPath{{Source: source, Target: "/tmp/watch-sync"}})
	require.NoError(t, err)
	assert.Equal(t, "one", readFile("/tmp/watch-sync/app.conf"))
	assert.Equal(t, "nested", readFile("/tmp/watch-sync/nested/nested.txt"))
	info, err := sftpConn.Lstat("/tmp/watch-sync/app.conf")
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o640), info.Mode().Perm())
	if runtime.GOOS != "windows" {
		link, err := sftpConn.ReadLink("/tmp/watch-sync/link")
		require.NoError(t, err)
		assert.Equal(t, "app.conf", link)
	}

	require.NoError(t, os.WriteFile(appConf, []byte("two"), 0o600))
	require.NoError(t, os.Chmod(appConf, 0o600))
	err = inst.Sync(ctx, []InstanceSyncPath{{Source: appConf, Target: "/tmp/watch-sync/app.conf"}})
	require.NoError(t, err)
	assert.Equal(t, "two", readFile("/tmp/watch-sync/app.conf"))
	info, err = sftpConn.Lstat("/tmp/watch-sync/app.conf")
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())

	require.NoError(t, os.Remove(nestedFile))
	err = inst.Sync(ctx, []InstanceSyncPath{{Source: nestedFile, Target: "/tmp/watch-sync/nested/nested.txt"}})
	require.NoError(t, err)
	_, err = sftpConn.Lstat("/tmp/watch-sync/nested/nested.txt")
	require.ErrorIs(t, err, os.ErrNotExist)

	require.NoError(t, os.RemoveAll(source))
	err = inst.Sync(ctx, []InstanceSyncPath{{Source: source, Target: "/tmp/watch-sync", KeepDir: true}})
	require.NoError(t, err)
	assert.Equal(t, "two", readFile("/tmp/watch-sync/app.conf"), "a kept directory must survive its source")
	err = inst.Sync(ctx, []InstanceSyncPath{{Source: source, Target: "/tmp/watch-sync"}})
	require.NoError(t, err)
	_, err = sftpConn.Lstat("/tmp/watch-sync")
	require.ErrorIs(t, err, os.ErrNotExist)

	err = inst.Sync(ctx, []InstanceSyncPath{{Source: appConf, Target: "relative"}})
	require.ErrorContains(t, err, "not absolute")
	err = inst.Sync(ctx, []InstanceSyncPath{{Source: appConf, Target: "/"}})
	require.ErrorContains(t, err, "refusing to delete the instance root")
	require.NoError(t, inst.Sync(ctx, nil))

	inst.Config.ConfigHash = "v1:new"
	require.NoError(t, inst.StampConfigHash(ctx))
	assert.False(t, inst.ConfigChanged())
	current, _, err := conn.GetInstance(ctx, c.incusProject, inst.IncusName(), nil)
	require.NoError(t, err)
	assert.Equal(t, "v1:new", current.Config[ConfigHashKey])
}
