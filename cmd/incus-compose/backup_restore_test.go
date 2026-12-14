package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lxc/incus-compose/client"
)

func TestPickBackupManifestByName(t *testing.T) {
	t.Run("matches an existing named backup", func(t *testing.T) {
		got, err := pickBackupManifestByName(newestFirst(), "second")
		require.NoError(t, err)

		assert.Equal(t, "2026-08-13T17:00:00Z", got.Timestamp)
		assert.Equal(t, "second", got.Name)
	})

	t.Run("unknown name fails", func(t *testing.T) {
		_, err := pickBackupManifestByName(newestFirst(), "missing")
		require.ErrorIs(t, err, client.ErrBackupNotFound)
	})

	t.Run("empty name fails even when unnamed backups exist", func(t *testing.T) {
		manifests := []backupManifest{
			{Timestamp: "2026-08-13T18:00:00Z", Name: ""},
		}

		_, err := pickBackupManifestByName(manifests, "")
		require.ErrorIs(t, err, errBackupNameRequired)
	})

	t.Run("no backups fails", func(t *testing.T) {
		_, err := pickBackupManifestByName(nil, "daily")
		require.ErrorIs(t, err, client.ErrBackupNotFound)
	})

	t.Run("duplicate legacy names fail as ambiguous", func(t *testing.T) {
		manifests := []backupManifest{
			{Timestamp: "2026-08-13T18:00:00Z", Name: "daily"},
			{Timestamp: "2026-08-13T17:00:00Z", Name: "daily"},
		}

		_, err := pickBackupManifestByName(manifests, "daily")
		require.ErrorIs(t, err, errBackupNameAmbiguous)
	})
}
