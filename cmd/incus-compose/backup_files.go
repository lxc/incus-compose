package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/lxc/incus-compose/client"
)

const (
	backupVolumeFilePrefix = "volume-"
	backupImageFilePrefix  = "image-"
	backupMetaFileSuffix   = ".meta.json"
)

// backupVolumeFile is the .meta.json of one exported volume.
type backupVolumeFile struct {
	Volume    string `json:"volume"`
	Project   string `json:"project"`
	Pool      string `json:"pool"`
	Timestamp string `json:"timestamp"`
	Name      string `json:"name"`

	Files  []string `json:"files"`
	SHA256 string   `json:"sha256"`
}

// backupImageFile is the .meta.json of one exported image.
type backupImageFile struct {
	client.ImageExport

	// Global is set for an image of the global project, not the compose one.
	Global bool `json:"global,omitempty"`

	// Files holds the metadata and then the rootfs, or one unified image.
	Files []string `json:"files"`
}

// writeBackupFile creates a data file, which must not exist yet, and adds what
// is written to sum.
func writeBackupFile(path string, sum hash.Hash, write func(w io.Writer) error) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}

	err = write(io.MultiWriter(f, sum))

	return errors.Join(err, f.Close())
}

// exportedFiles lists what an export left in dir: each description, followed by
// the data files it names.
func exportedFiles(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}

	files := []string{}
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, backupMetaFileSuffix) ||
			!strings.HasPrefix(name, backupVolumeFilePrefix) && !strings.HasPrefix(name, backupImageFilePrefix) {
			continue
		}

		content, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return nil, err
		}

		meta := struct {
			Files []string `json:"files"`
		}{}

		err = json.Unmarshal(content, &meta)
		if err != nil {
			return nil, fmt.Errorf("decoding %s: %w", name, err)
		}

		files = append(files, name)
		for _, file := range meta.Files {
			// The names come from a file somebody handed over.
			if file != filepath.Base(file) {
				return nil, fmt.Errorf("%s: %q is not a plain file name", name, file)
			}

			files = append(files, file)
		}
	}

	return files, nil
}

// replaceExport removes the old files from dir and moves the export in staging
// there, descriptions last: a data file without one reads as unfinished.
func replaceExport(staging string, dir string, old []string) error {
	entries, err := os.ReadDir(staging)
	if err != nil {
		return err
	}

	for _, name := range old {
		err = os.Remove(filepath.Join(dir, name))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}

	for _, meta := range []bool{false, true} {
		for _, entry := range entries {
			if strings.HasSuffix(entry.Name(), backupMetaFileSuffix) != meta {
				continue
			}

			err = os.Rename(filepath.Join(staging, entry.Name()), filepath.Join(dir, entry.Name()))
			if err != nil {
				return err
			}
		}
	}

	return nil
}

// checkBackupFiles compares the data files, read one after the other, to sum.
func checkBackupFiles(dir string, files []string, sum string) error {
	actual := sha256.New()

	for _, name := range files {
		// The names come from a file somebody handed over.
		if name != filepath.Base(name) {
			return fmt.Errorf("%q is not a plain file name", name)
		}

		f, err := os.Open(filepath.Join(dir, name))
		if err != nil {
			return err
		}

		_, err = io.Copy(actual, f)
		_ = f.Close()
		if err != nil {
			return err
		}
	}

	if hex.EncodeToString(actual.Sum(nil)) != sum {
		return fmt.Errorf("%s: the checksum does not match, the export is damaged", strings.Join(files, ", "))
	}

	return nil
}

// readBackupDir reads and checks everything `backup export` wrote to dir.
func readBackupDir(dir string) ([]backupVolumeFile, []backupImageFile, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, nil, err
	}

	volumes := []backupVolumeFile{}
	images := []backupImageFile{}
	data := []string{}
	described := []string{}

	for _, entry := range entries {
		name := entry.Name()
		isVolume := strings.HasPrefix(name, backupVolumeFilePrefix)

		if !isVolume && !strings.HasPrefix(name, backupImageFilePrefix) {
			continue
		}

		if !strings.HasSuffix(name, backupMetaFileSuffix) {
			data = append(data, name)
			continue
		}

		content, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return nil, nil, err
		}

		if isVolume {
			volume := backupVolumeFile{}

			err = json.Unmarshal(content, &volume)
			if err != nil {
				return nil, nil, fmt.Errorf("decoding %s: %w", name, err)
			}

			if volume.Volume == "" || len(volume.Files) != 1 {
				return nil, nil, fmt.Errorf("%s does not describe a volume", name)
			}

			if slices.ContainsFunc(volumes, func(v backupVolumeFile) bool { return v.Volume == volume.Volume }) {
				return nil, nil, fmt.Errorf("%s: the volume %s is there twice", name, volume.Volume)
			}

			err = checkBackupFiles(dir, volume.Files, volume.SHA256)
			if err != nil {
				return nil, nil, fmt.Errorf("checking %s: %w", name, err)
			}

			volumes = append(volumes, volume)
			described = append(described, volume.Files...)

			continue
		}

		image := backupImageFile{}

		err = json.Unmarshal(content, &image)
		if err != nil {
			return nil, nil, fmt.Errorf("decoding %s: %w", name, err)
		}

		if len(image.Aliases) == 0 || len(image.Fingerprint) != sha256.Size*2 || len(image.Files) < 1 || len(image.Files) > 2 {
			return nil, nil, fmt.Errorf("%s does not describe an image", name)
		}

		err = checkBackupFiles(dir, image.Files, image.SHA256)
		if err != nil {
			return nil, nil, fmt.Errorf("checking %s: %w", name, err)
		}

		images = append(images, image)
		described = append(described, image.Files...)
	}

	// The description is written last, so a file without one was cut off.
	for _, name := range data {
		if !slices.Contains(described, name) {
			return nil, nil, fmt.Errorf("%s has no %s, the export did not finish", name, backupMetaFileSuffix)
		}
	}

	if len(volumes) == 0 && len(images) == 0 {
		return nil, nil, fmt.Errorf("no exported volumes or images in %s", dir)
	}

	return volumes, images, nil
}
