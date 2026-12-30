package client

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"

	"github.com/pkg/sftp"
)

// InstanceSyncPath maps one local path to its path inside an instance.
type InstanceSyncPath struct {
	Source string
	Target string
	// KeepDir leaves a directory at Target in place when Source is gone.
	KeepDir bool
}

// Sync copies local files into the instance and deletes targets whose source disappeared.
func (r *Instance) Sync(ctx context.Context, paths []InstanceSyncPath) error {
	if !r.IsEnsured() {
		return ErrNotEnsured
	}
	if len(paths) == 0 {
		return nil
	}
	for _, mapping := range paths {
		if mapping.Source == "" {
			return errors.New("sync source is empty")
		}
		if !path.IsAbs(mapping.Target) {
			return fmt.Errorf("sync target %q is not absolute", mapping.Target)
		}
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	conn, err := r.client.Connection()
	if err != nil {
		return err
	}
	sftpConn, err := conn.GetInstanceFileSFTP(ctx, r.client.incusProject, r.incusName)
	if err != nil {
		return ErrCreate.WithText("connecting to instance SFTP").Wrap(err)
	}
	defer r.client.WarnError(sftpConn.Close, "Failed to close a sFTP connection")

	volumes := map[string]*sftp.Client{}
	defer func() {
		for _, conn := range volumes {
			r.client.WarnError(conn.Close, "Failed to close a volume sFTP connection")
		}
	}()

	var errs error
	for _, mapping := range paths {
		err := r.syncPath(ctx, sftpConn, volumes, mapping)
		if err != nil {
			errs = errors.Join(errs, fmt.Errorf("syncing %s to %s: %w", mapping.Source, mapping.Target, err))
		}
	}
	return errs
}

func (r *Instance) syncPath(ctx context.Context, sftpConn *sftp.Client, volumes map[string]*sftp.Client, mapping InstanceSyncPath) error {
	source, target := mapping.Source, path.Clean(mapping.Target)

	device, volumeTarget := r.volumeTarget(target)
	if device != "" {
		conn, err := r.volumeSFTP(ctx, volumes, device)
		if err != nil {
			return err
		}
		sftpConn = conn
		target = volumeTarget
	}

	info, err := os.Lstat(source)
	if os.IsNotExist(err) {
		if mapping.KeepDir {
			existing, err := sftpConn.Stat(target)
			if err == nil && existing.IsDir() {
				return nil
			}
		}
		if target == "/" {
			return errors.New("refusing to delete the instance root or a volume root")
		}
		return removeSFTPAll(sftpConn, target)
	}
	if err != nil {
		return err
	}

	if info.IsDir() {
		return r.syncDir(sftpConn, source, target, info)
	}
	return r.syncFile(sftpConn, source, target, info)
}

func (r *Instance) syncDir(sftpConn *sftp.Client, source, target string, info os.FileInfo) error {
	err := r.syncDirectory(sftpConn, target, info)
	if err != nil {
		return err
	}

	return filepath.WalkDir(source, func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if name == source {
			return nil
		}
		rel, err := filepath.Rel(source, name)
		if err != nil {
			return err
		}
		target := path.Join(target, filepath.ToSlash(rel))
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return r.syncDirectory(sftpConn, target, info)
		}
		return r.syncFile(sftpConn, name, target, info)
	})
}

func (r *Instance) syncDirectory(sftpConn *sftp.Client, target string, info os.FileInfo) error {
	uid, gid := int64(r.State().UID), int64(r.State().GID)
	mode := info.Mode().Perm()
	err := sftpRecursiveMkdir(r.client, sftpConn, path.Dir(target), nil, uid, gid)
	if err != nil {
		return err
	}
	existing, err := sftpConn.Lstat(target)
	if err == nil && !existing.IsDir() {
		err := removeSFTPAll(sftpConn, target)
		if err != nil {
			return err
		}
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}

	return sftpCreateFile(r.client, sftpConn, target, instanceFileArgs{
		UID:  uid,
		GID:  gid,
		Mode: int(mode),
		Type: "directory",
	}, true)
}

func (r *Instance) syncFile(sftpConn *sftp.Client, source, target string, info os.FileInfo) error {
	uid, gid := int64(r.State().UID), int64(r.State().GID)
	err := sftpRecursiveMkdir(r.client, sftpConn, path.Dir(target), nil, uid, gid)
	if err != nil {
		return err
	}

	if info.Mode()&os.ModeSymlink != 0 {
		link, err := os.Readlink(source)
		if err != nil {
			return err
		}
		err = removeSFTPAll(sftpConn, target)
		if err != nil {
			return err
		}
		return sftpCreateFile(r.client, sftpConn, target, instanceFileArgs{
			Content: NewReaderFromBytes([]byte(link)),
			UID:     -1,
			GID:     -1,
			Mode:    -1,
			Type:    "symlink",
		}, true)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("unsupported file type %s", info.Mode().Type())
	}

	existing, err := sftpConn.Lstat(target)
	if err == nil && !existing.Mode().IsRegular() {
		err := removeSFTPAll(sftpConn, target)
		if err != nil {
			return err
		}
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}

	return r.pushFile(sftpConn, InstanceFile{
		File:      source,
		Target:    target,
		Mode:      int(info.Mode().Perm()),
		DirMode:   0o755,
		Overwrite: true,
	})
}

func removeSFTPAll(sftpConn *sftp.Client, target string) error {
	info, err := sftpConn.Lstat(target)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		err = sftpConn.Remove(target)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}

	entries, err := sftpConn.ReadDir(target)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		err = removeSFTPAll(sftpConn, path.Join(target, entry.Name()))
		if err != nil {
			return err
		}
	}
	err = sftpConn.RemoveDirectory(target)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
