package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lxc/incus-compose/client"
)

// writeExportedVolume writes one volume the way `backup export` lays it out.
func writeExportedVolume(t *testing.T, dir string, name string, content string) {
	t.Helper()

	file := backupVolumeFilePrefix + name + ".tar.gz"
	sum := sha256.New()

	err := writeBackupFile(filepath.Join(dir, file), sum, func(w io.Writer) error {
		_, err := io.WriteString(w, content)

		return err
	})
	require.NoError(t, err)

	meta, err := json.Marshal(backupVolumeFile{Volume: name, Files: []string{file}, SHA256: hex.EncodeToString(sum.Sum(nil))})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, backupVolumeFilePrefix+name+backupMetaFileSuffix), meta, 0o600))
}

func TestReadBackupDir(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		change  func(t *testing.T, dir string)
		volumes int
		images  int
		wantErr string
	}{
		{
			name:    "complete",
			change:  func(*testing.T, string) {},
			volumes: 2,
			images:  1,
		},
		{
			name: "removing one volume's files leaves the others",
			change: func(t *testing.T, dir string) {
				require.NoError(t, os.Remove(filepath.Join(dir, "volume-one.tar.gz")))
				require.NoError(t, os.Remove(filepath.Join(dir, "volume-one.meta.json")))
			},
			volumes: 1,
			images:  1,
		},
		{
			name: "files of others are left alone",
			change: func(t *testing.T, dir string) {
				require.NoError(t, os.WriteFile(filepath.Join(dir, "README"), []byte("mine"), 0o600))
			},
			volumes: 2,
			images:  1,
		},
		{
			name: "a damaged tarball",
			change: func(t *testing.T, dir string) {
				require.NoError(t, os.WriteFile(filepath.Join(dir, "volume-one.tar.gz"), []byte("cut"), 0o600))
			},
			wantErr: "checksum",
		},
		{
			name: "a data file without a description",
			change: func(t *testing.T, dir string) {
				require.NoError(t, os.Remove(filepath.Join(dir, "volume-one.meta.json")))
			},
			wantErr: "did not finish",
		},
		{
			name: "a description without its data file",
			change: func(t *testing.T, dir string) {
				require.NoError(t, os.Remove(filepath.Join(dir, "volume-one.tar.gz")))
			},
			wantErr: "no such file",
		},
		{
			name: "a data file outside the directory",
			change: func(t *testing.T, dir string) {
				meta := `{"volume":"one","files":["../secret"],"sha256":""}`
				require.NoError(t, os.WriteFile(filepath.Join(dir, "volume-one.meta.json"), []byte(meta), 0o600))
			},
			wantErr: "not a plain file name",
		},
		{
			name: "one volume described twice",
			change: func(t *testing.T, dir string) {
				meta, err := os.ReadFile(filepath.Join(dir, "volume-one.meta.json"))
				require.NoError(t, err)
				require.NoError(t, os.WriteFile(filepath.Join(dir, "volume-three.meta.json"), meta, 0o600))
			},
			wantErr: "there twice",
		},
		{
			name: "nothing exported",
			change: func(t *testing.T, dir string) {
				require.NoError(t, os.RemoveAll(dir))
				require.NoError(t, os.Mkdir(dir, 0o700))
			},
			wantErr: "no exported volumes or images",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			dir := filepath.Join(t.TempDir(), "export")
			require.NoError(t, os.Mkdir(dir, 0o700))

			writeExportedVolume(t, dir, "one", "first")
			writeExportedVolume(t, dir, "two", "second")

			// An image is checked over both of its files, which is the fingerprint an upload gets.
			require.NoError(t, os.WriteFile(filepath.Join(dir, "image-app.tar.xz"), []byte("meta"), 0o600))
			require.NoError(t, os.WriteFile(filepath.Join(dir, "image-app.rootfs.squashfs"), []byte("rootfs"), 0o600))
			sum := sha256.Sum256([]byte("metarootfs"))
			meta, err := json.Marshal(backupImageFile{
				ImageExport: client.ImageExport{
					Aliases:     []string{"docker.io/library/app:1"},
					Fingerprint: strings.Repeat("a", 64),
					SHA256:      hex.EncodeToString(sum[:]),
				},
				Files: []string{"image-app.tar.xz", "image-app.rootfs.squashfs"},
			})
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(filepath.Join(dir, "image-app.meta.json"), meta, 0o600))

			tt.change(t, dir)

			volumes, images, err := readBackupDir(dir)
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				return
			}

			require.NoError(t, err)
			assert.Len(t, volumes, tt.volumes)
			assert.Len(t, images, tt.images)
		})
	}
}

func TestReplaceExport(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	staging := filepath.Join(dir, "staging")
	require.NoError(t, os.Mkdir(staging, 0o700))

	writeExportedVolume(t, dir, "kept", "old")
	writeExportedVolume(t, dir, "dropped", "old")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "image-of-my-cat.png"), []byte("mine"), 0o600))
	writeExportedVolume(t, staging, "kept", "new")

	old, err := exportedFiles(dir)
	require.NoError(t, err)
	require.NoError(t, replaceExport(staging, dir, old))

	content, err := os.ReadFile(filepath.Join(dir, "volume-kept.tar.gz"))
	require.NoError(t, err)
	assert.Equal(t, "new", string(content))
	assert.FileExists(t, filepath.Join(dir, "volume-kept.meta.json"))
	assert.NoFileExists(t, filepath.Join(dir, "volume-dropped.tar.gz"))
	assert.NoFileExists(t, filepath.Join(dir, "volume-dropped.meta.json"))
	assert.FileExists(t, filepath.Join(dir, "image-of-my-cat.png"), "a file no export wrote must stay")
}

func TestExportedFilesRefusesPathsOutside(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "volume-one.meta.json"), []byte(`{"files":["../secret"]}`), 0o600))

	_, err := exportedFiles(dir)
	require.ErrorContains(t, err, "not a plain file name")
}
