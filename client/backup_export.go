package client

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"time"

	incusApi "github.com/lxc/incus/v7/shared/api"
	"github.com/lxc/incus/v7/shared/units"

	"github.com/lxc/incus-compose/iclient"
)

// backupExportExpiry bounds how long the server keeps a tarball whose export
// was cut off.
const backupExportExpiry = 24 * time.Hour

// progressWriter reports how much of total went through it.
type progressWriter struct {
	w       io.Writer
	report  func(Progress)
	total   int64
	written int64
	started time.Time
	last    time.Time
}

// NewProgressWriter returns a writer to w that reports its share of total, which
// is 0 or less when it is not known.
func NewProgressWriter(w io.Writer, total int64, report func(Progress)) io.Writer {
	now := time.Now()

	return &progressWriter{w: w, report: report, total: total, started: now, last: now}
}

func (p *progressWriter) Write(b []byte) (int, error) {
	n, err := p.w.Write(b)
	p.written += int64(n)

	// The plain renderer prints a line for each of these.
	now := time.Now()
	if now.Sub(p.last) < time.Second {
		return n, err
	}
	p.last = now

	speed := units.GetByteSizeString(int64(float64(p.written)/now.Sub(p.started).Seconds()), 2) + "/s"
	if p.total > 0 {
		percent := int(p.written * 100 / p.total)
		p.report(Progress{Percent: percent, Text: fmt.Sprintf("%d%% (%s)", percent, speed)})
	} else {
		p.report(Progress{Percent: -1, Text: fmt.Sprintf("%s (%s)", units.GetByteSizeString(p.written, 2), speed)})
	}

	return n, err
}

// BackupExportVolume writes one restore point of a backup volume to w as a
// gzipped tarball.
func BackupExportVolume(ctx context.Context, bc *Client, volume VolumeInfos, timestamp string, w io.Writer, report func(Progress)) error {
	conn, err := bc.Connection()
	if err != nil {
		return err
	}

	mirror, _, err := conn.GetStoragePoolVolume(ctx, bc.incusProject, volume.Pool, "custom", volume.Name, nil)
	if err != nil {
		return ErrBackupNotFound.WithText(volume.Name).Wrap(err)
	}

	report(Progress{Percent: -1, Text: "copying the restore point"})

	// Incus exports a volume's current content only, so the restore point
	// becomes a volume of its own first.
	temp := fmt.Sprintf("ic-export-%d", time.Now().UnixNano())
	req := incusApi.StorageVolumesPost{
		Name:             temp,
		Type:             mirror.Type,
		ContentType:      mirror.ContentType,
		StorageVolumePut: incusApi.StorageVolumePut{Config: mirror.Config, Description: mirror.Description},
		Source: incusApi.StorageVolumeSource{
			Name: volume.Name + "/" + timestamp,
			Type: "copy",
			Pool: volume.Pool,
		},
	}

	args := iclient.CopyStoragePoolVolumeArgs{}
	if mirror.Location != "" && mirror.Location != "none" {
		req.Source.Location = mirror.Location
		args.Target = mirror.Location
	}

	op, err := conn.CopyStoragePoolVolume(ctx, bc.incusProject, volume.Pool, req, &args)
	if err == nil {
		_, err = iclient.WaitOperation(ctx, op)
	}
	if err != nil {
		return ErrBackupFailed.WithText("copying the restore point of " + volume.Name).Wrap(err)
	}

	defer bc.WarnError(func() error {
		return conn.DeleteStoragePoolVolume(context.WithoutCancel(ctx), bc.incusProject, volume.Pool, "custom", temp,
			&iclient.DeleteStoragePoolVolumeArgs{Target: args.Target})
	}, "Failed to delete a temporary export volume")

	report(Progress{Percent: -1, Text: "packing"})

	op, err = conn.CreateStoragePoolVolumeBackup(ctx, bc.incusProject, volume.Pool, temp, incusApi.StorageVolumeBackupsPost{
		Name:                 "export",
		ExpiresAt:            time.Now().Add(backupExportExpiry),
		VolumeOnly:           true,
		CompressionAlgorithm: "gzip",
	})
	if err == nil {
		_, err = iclient.WaitOperation(ctx, op)
	}
	if err != nil {
		return ErrBackupFailed.WithText("packing " + volume.Name).Wrap(err)
	}

	defer bc.WarnError(func() error {
		op, err := conn.DeleteStoragePoolVolumeBackup(context.WithoutCancel(ctx), bc.incusProject, volume.Pool, temp, "export")
		if err != nil {
			return err
		}

		_, err = iclient.WaitOperation(context.WithoutCancel(ctx), op)

		return err
	}, "Failed to delete a temporary volume tarball")

	tarball, size, err := conn.GetStoragePoolVolumeBackupFile(ctx, bc.incusProject, volume.Pool, temp, "export")
	if err != nil {
		return ErrBackupFailed.WithText("downloading " + volume.Name).Wrap(err)
	}
	defer func() { _ = tarball.Close() }()

	_, err = io.Copy(NewProgressWriter(w, size, report), tarball)
	if err != nil {
		return ErrBackupFailed.WithText("downloading " + volume.Name).Wrap(err)
	}

	return nil
}

// ImageExport is an image as it travels between projects in files.
type ImageExport struct {
	Aliases      []string          `json:"aliases"`
	Properties   map[string]string `json:"properties"`
	Type         string            `json:"type"`
	Architecture string            `json:"architecture"`

	// Fingerprint is the one on the source. An upload gets SHA256 instead, and
	// for a pulled OCI image the two differ.
	Fingerprint string `json:"fingerprint"`
	SHA256      string `json:"sha256"`

	// Size is only known on the source.
	Size int64 `json:"-"`
}

// ImageCacheAlias returns the alias the image cache holds an image of that
// Incus architecture under.
func ImageCacheAlias(alias string, architecture string) string {
	return alias + "/" + archPlatform(architecture)
}

// ProjectImages returns the images behind the aliases in the project, one entry
// per image however many of the aliases point to it.
func ProjectImages(ctx context.Context, c *Client, aliases []string) ([]*ImageExport, error) {
	conn, err := c.Connection()
	if err != nil {
		return nil, err
	}

	images := []*ImageExport{}
	byFingerprint := map[string]*ImageExport{}

	for _, name := range aliases {
		alias, _, err := conn.GetImageAlias(ctx, c.incusProject, name, nil)
		if err != nil {
			return nil, ErrNotFound.WithKindName(KindImage, name).Wrap(err)
		}

		known, ok := byFingerprint[alias.Target]
		if ok {
			known.Aliases = append(known.Aliases, name)
			continue
		}

		info, _, err := conn.GetImage(ctx, c.incusProject, alias.Target, nil)
		if err != nil {
			return nil, ErrNotFound.WithKindName(KindImage, name).Wrap(err)
		}

		image := &ImageExport{
			Aliases:      []string{name},
			Properties:   info.Properties,
			Type:         info.Type,
			Architecture: info.Architecture,
			Fingerprint:  info.Fingerprint,
			Size:         info.Size,
		}
		byFingerprint[alias.Target] = image
		images = append(images, image)
	}

	return images, nil
}

// imageImportPlan is what a project lacks of an image.
type imageImportPlan struct {
	// fingerprint is the copy the project already has, empty without one.
	fingerprint string
	missing     []incusApi.ImageAlias
	stale       []string
}

func planImageImport(ctx context.Context, c *Client, image ImageExport) (imageImportPlan, error) {
	plan := imageImportPlan{}

	conn, err := c.Connection()
	if err != nil {
		return plan, err
	}

	for _, fingerprint := range []string{image.Fingerprint, image.SHA256} {
		_, _, err := conn.GetImage(ctx, c.incusProject, fingerprint, nil)
		if err == nil {
			plan.fingerprint = fingerprint
			break
		}
		if !incusApi.StatusErrorCheck(err, http.StatusNotFound) {
			return plan, ErrUnknown.Wrap(err)
		}
	}

	for _, name := range image.Aliases {
		alias, _, err := conn.GetImageAlias(ctx, c.incusProject, name, nil)
		if err != nil && !incusApi.StatusErrorCheck(err, http.StatusNotFound) {
			return plan, ErrUnknown.Wrap(err)
		}

		if err == nil && alias.Target == plan.fingerprint {
			continue
		}

		plan.missing = append(plan.missing, incusApi.ImageAlias{Name: name})

		if err != nil {
			continue
		}

		if !c.FeaturesImages() {
			return plan, ErrRestoreFailed.WithKindName(KindImage, name).
				WithText("the project shares its images with the default project, where the name belongs to another image")
		}

		plan.stale = append(plan.stale, alias.Target)
	}

	return plan, nil
}

// CheckImageImport reports whether ImportImage would refuse the image.
func CheckImageImport(ctx context.Context, c *Client, image ImageExport) error {
	_, err := planImageImport(ctx, c, image)

	return err
}

// ImportImage loads an image into the project and reports whether that took an
// upload. A nil rootfs means meta is a unified image.
func ImportImage(ctx context.Context, c *Client, image ImageExport, meta io.Reader, rootfs io.Reader) (bool, error) {
	plan, err := planImageImport(ctx, c, image)
	if err != nil {
		return false, err
	}

	conn, err := c.Connection()
	if err != nil {
		return false, err
	}

	for _, fingerprint := range plan.stale {
		err = deleteImage(ctx, conn, c.incusProject, fingerprint)
		// Two aliases can have pointed to the one image.
		if err != nil && !incusApi.StatusErrorCheck(err, http.StatusNotFound) {
			return false, ErrRestoreFailed.WithText("removing the previous image " + fingerprint).Wrap(err)
		}
	}

	if plan.fingerprint != "" {
		for _, alias := range plan.missing {
			err = conn.CreateImageAlias(ctx, c.incusProject, incusApi.ImageAliasesPost{
				ImageAliasesEntry: incusApi.ImageAliasesEntry{
					Name:                 alias.Name,
					Type:                 image.Type,
					ImageAliasesEntryPut: incusApi.ImageAliasesEntryPut{Target: plan.fingerprint},
				},
			})
			if err != nil {
				return false, ErrRestoreFailed.WithKindName(KindImage, alias.Name).Wrap(err)
			}
		}

		return false, nil
	}

	op, err := conn.CreateImage(ctx, c.incusProject, incusApi.ImagesPost{
		Aliases:  plan.missing,
		ImagePut: incusApi.ImagePut{Properties: image.Properties},
	}, &iclient.ImageCreateArgs{
		MetaFile:   meta,
		MetaName:   "metadata.tar",
		RootfsFile: rootfs,
		RootfsName: "rootfs.tar",
		Type:       image.Type,
	})
	if err == nil {
		_, err = iclient.WaitOperation(ctx, op)
	}
	if err != nil {
		return false, ErrRestoreFailed.WithKindName(KindImage, image.Aliases[0]).Wrap(err)
	}

	return true, nil
}
