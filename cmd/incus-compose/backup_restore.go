package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/mattn/go-isatty"
	"github.com/urfave/cli/v3"

	"github.com/lxc/incus-compose/client"
	"github.com/lxc/incus-compose/project"
)

var (
	errBackupNameRequired  = errors.New("--name requires a backup name")
	errBackupNameAmbiguous = errors.New("multiple backups share this name; restore by timestamp")
)

// backupRestoreConfirm asks before overwriting live data. from names the
// backup, and lost the volumes --down deletes that it does not hold.
func backupRestoreConfirm(w io.Writer, from string, volumes []string, lost []string) (bool, error) {
	_, err := fmt.Fprintf(w, "This overwrites %d volume(s) with the backup %s: %s\n",
		len(volumes), from, strings.Join(volumes, ", "))
	if err != nil {
		return false, err
	}

	if len(lost) > 0 {
		_, err = fmt.Fprintf(w, "It deletes %d volume(s) the backup does not hold: %s\n", len(lost), strings.Join(lost, ", "))
		if err != nil {
			return false, err
		}
	}

	if !isatty.IsTerminal(os.Stdin.Fd()) {
		return false, errors.New("refusing to restore without a terminal to confirm on, pass --yes")
	}

	_, err = fmt.Fprint(w, "Everything written since is lost. Continue? [y/N] ")
	if err != nil {
		return false, err
	}

	answer, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil {
		return false, err
	}

	answer = strings.ToLower(strings.TrimSpace(answer))

	return answer == "y" || answer == "yes", nil
}

func newBackupRestoreCommand(g *globalFlags) *cli.Command {
	var byName bool
	var onlyVolumes []string
	var dryRun bool
	var yes bool
	var pool string
	var dir string
	var downFirst bool

	return &cli.Command{
		Name:          "restore",
		Usage:         "Restore project volumes from a backup",
		ArgsUsage:     "[TIMESTAMP|NAME] [SERVICE...]",
		ShellComplete: completeServiceAfterFirst(g),
		Flags: []cli.Flag{
			&cli.BoolFlag{
				Name:        "name",
				Usage:       "Select backup by name instead of timestamp",
				Destination: &byName,
			},
			&cli.StringFlag{
				Name:        "directory",
				Aliases:     []string{"d"},
				Usage:       "Restore the volumes and images `backup export` wrote to this directory",
				TakesFile:   true,
				Destination: &dir,
			},
			&cli.BoolFlag{
				Name:        "down",
				Usage:       "Remove the project's containers, networks and volumes first",
				Destination: &downFirst,
			},
			&cli.StringSliceFlag{
				Name:        "volume",
				Usage:       "Restore only this volume (repeatable)",
				Destination: &onlyVolumes,
				Sources:     cli.EnvVars("INCUS_COMPOSE_BACKUP_RESTORE_VOLUME"),
			},
			&cli.BoolFlag{
				Name:        "dry-run",
				Usage:       "Print what would be restored and stop",
				Destination: &dryRun,
			},
			&cli.BoolFlag{
				Name:        "yes",
				Usage:       "Restore without asking; required without a terminal",
				Destination: &yes,
			},
			backupPoolFlag(&pool),
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			if byName && cmd.Args().First() == "" {
				return errBackupNameRequired
			}

			switch {
			case dir != "" && byName:
				return errors.New("--name selects a recorded backup, it does not go with --directory")
			case downFirst && len(onlyVolumes) > 0:
				return errors.New("--down is for the whole project, it does not go with --volume")
			}

			p, gc, err := loadCompose(ctx, g)
			if err != nil {
				return err
			}

			var (
				bc           *client.Client
				backupConfig client.BackupConfig
				m            backupManifest
				volumeFiles  []backupVolumeFile
				imageFiles   []backupImageFile
				services     []string
				held         []string
				from         string
			)

			if dir != "" {
				volumeFiles, imageFiles, err = readBackupDir(dir)
				if err != nil {
					gc.LogError("Reading the exported backup", "error", err)
					return errLogged.Wrap(err)
				}

				for _, v := range volumeFiles {
					held = append(held, v.Volume)
				}

				services = cmd.Args().Slice()
				for _, s := range services {
					_, ok := p.Services[s]
					if !ok {
						return fmt.Errorf("no service %q; with --directory every argument is a service", s)
					}
				}

				from = "in " + dir
			} else {
				bc, err = backupClient(gc, p.Name)
				if err != nil {
					gc.LogError("Getting the backup project", "error", err)
					return errLogged.Wrap(err)
				}
				defer func() { _ = bc.Done() }()

				backupConfig = resolveBackupConfig(pool, p, bc)

				manifests, err := readBackupManifests(ctx, bc, backupConfig)
				if err != nil {
					gc.LogError("Reading the backup manifests", "error", err)
					return errLogged.Wrap(err)
				}

				if byName {
					args := cmd.Args().Slice()
					m, err = pickBackupManifestByName(manifests, args[0])
					services = args[1:]
				} else {
					var timestamp string
					timestamp, services = splitBackupArgs(manifests, cmd.Args().Slice())
					m, err = pickBackupManifest(manifests, timestamp)
				}
				if err != nil {
					gc.LogError("Finding the backup", "error", err)
					return errLogged.Wrap(err)
				}

				backupConfig.Timestamp = m.Timestamp

				for _, v := range m.Volumes {
					held = append(held, v.Source.Name)
				}

				from = "taken at " + m.Timestamp
			}

			if downFirst && len(services) > 0 {
				return errors.New("--down is for the whole project, it does not go with services")
			}

			created := false

			c, err := ensureProject(gc, p)
			if errors.Is(err, client.ErrNotFound) {
				if dryRun {
					_, err = fmt.Fprintf(cmd.Root().Writer, "Would create the project %s and restore the backup %s: %s\n",
						p.Name, from, strings.Join(held, ", "))

					return err
				}

				created = true
				c, err = ensureProject(gc, p, client.EnsureProjectWithCreate())
			}
			if err != nil {
				gc.LogError("Getting the incus project", "error", err)
				return errLogged.Wrap(err)
			}

			err = c.Open()
			if err != nil {
				c.LogError("Opening the project client", "error", err)
				return errLogged.Wrap(err)
			}
			defer func() { _ = c.Done() }()

			if created {
				err = gc.UpdateProjectConfig(p.Name, map[string]string{storagePoolKey: c.Config().DefaultStoragePool})
				if err != nil {
					c.LogWarn("Persisting the storage pool", "error", err)
				}
			}

			adoptStoragePool(g, c)

			// Clones look at what is there now, so that c starts from what --down left.
			existing, err := existingVolumes(ctx, p, c.Clone())
			if err != nil {
				c.LogError("Reading the project's volumes", "error", err)
				return errLogged.Wrap(err)
			}

			resources, err := p.Resources(ctx, c)
			if err != nil {
				c.LogError("Getting project resources", "error", err)
				return errLogged.Wrap(err)
			}

			known, err := projectVolumeNames(ctx, p, c.Clone())
			if err != nil {
				c.LogError("Listing the project volumes", "error", err)
				return errLogged.Wrap(err)
			}

			for _, name := range held {
				if !slices.Contains(known, name) {
					c.LogWarn("Skipping a volume that is not a named volume of the compose file", "volume", name)
				}
			}

			myResources := filterResources(p, resources, filterResourcesArgs{
				OnlyServices: services,
				IncludeKinds: []client.Kind{client.KindStorageVolume},
			})

			volumes := restorableVolumes(held, myResources, onlyVolumes)
			if len(volumes) == 0 && len(imageFiles) == 0 {
				c.LogWarn("No volumes to restore found")
				return nil
			}

			names := make([]string, 0, len(volumes))
			overwritten := []string{}
			blocked := []string{}
			for _, v := range volumes {
				names = append(names, v.IncusName())

				_, exists := existing[v.IncusName()]
				if !exists {
					continue
				}

				overwritten = append(overwritten, v.IncusName())

				// Incus creates a volume from a tarball, it does not overwrite one,
				// and --down leaves external volumes alone.
				if dir != "" && (v.Config.External || !downFirst) {
					blocked = append(blocked, v.IncusName())
				}
			}

			if len(blocked) > 0 {
				err = fmt.Errorf("these volumes exist already: %s", strings.Join(blocked, ", "))
				c.LogError("Refusing to restore from files", "error", err, "hint", "--down removes all but external ones")
				return errLogged.Wrap(err)
			}

			// --down deletes the volumes, so what replaces them has to be there.
			for _, v := range m.Volumes {
				if !slices.Contains(names, v.Source.Name) {
					continue
				}

				pool := v.Backup.Pool
				if pool == "" {
					pool = backupConfig.Pool
				}

				snapshots, err := client.BackupSnapshots(ctx, bc, pool, v.Backup.Name)
				if err != nil {
					c.LogError("Reading the backup volume", "volume", v.Backup.Name, "error", err)
					return errLogged.Wrap(err)
				}

				if !slices.Contains(snapshots, m.Timestamp) {
					err = client.ErrBackupNotFound.WithText(v.Source.Name)
					c.LogError("Checking the backup", "error", err)
					return errLogged.Wrap(err)
				}
			}

			isGlobal := func(image backupImageFile) bool { return image.Global }

			var sys *client.Client
			if slices.ContainsFunc(imageFiles, isGlobal) {
				sys, err = gc.EnsureProject(gc.GlobalProject())
				if errors.Is(err, client.ErrNotFound) {
					err = nil

					if gc.Restricted() {
						c.LogWarn("Skipping the sidecar and helper images: a restricted certificate cannot create their project",
							"project", gc.GlobalProject())
						imageFiles = slices.DeleteFunc(imageFiles, isGlobal)
					}
				}
				if err != nil {
					c.LogError("Getting the global project", "error", err)
					return errLogged.Wrap(err)
				}
			}

			for _, image := range imageFiles {
				target := c
				if image.Global {
					target = sys
				}

				// A global project that is still to be created holds nothing to conflict with.
				if target == nil {
					continue
				}

				err = client.CheckImageImport(ctx, target, image.ImageExport)
				if err != nil {
					c.LogError("Checking the images", "error", err)
					return errLogged.Wrap(err)
				}
			}

			lost := []string{}
			if downFirst {
				for name, v := range existing {
					if !v.Config.External && !slices.Contains(names, name) {
						lost = append(lost, name)
					}
				}
				slices.Sort(lost)
			}

			if dryRun {
				_, err = fmt.Fprintf(cmd.Root().Writer, "Would restore %d volume(s) and %d image(s) from the backup %s: %s\n",
					len(names), len(imageFiles), from, strings.Join(names, ", "))
				if err != nil || len(lost) == 0 {
					return err
				}

				_, err = fmt.Fprintf(cmd.Root().Writer, "Would delete %d volume(s) the backup does not hold: %s\n",
					len(lost), strings.Join(lost, ", "))

				return err
			}

			if !downFirst {
				running, err := runningInstances(ctx, p, c.Clone(), services)
				if err != nil {
					c.LogError("Checking which services are running", "error", err)
					return errLogged.Wrap(err)
				}

				if len(running) > 0 {
					c.LogError("Refusing to restore into running services",
						"services", strings.Join(running, ", "), "hint", "incus-compose stop, or --down")

					return errLogged.Wrap(errors.New("the services holding these volumes are running"))
				}
			}

			if !yes && !created && (downFirst || len(overwritten) > 0) {
				ok, err := backupRestoreConfirm(cmd.Root().Writer, from, overwritten, lost)
				if err != nil {
					c.LogError("Confirming", "error", err)
					return errLogged.Wrap(err)
				}

				if !ok {
					c.LogInfo("Leaving the volumes alone")
					return nil
				}
			}

			if downFirst && !created {
				if gc.Restricted() {
					p.ClientConfig.DNS.Disabled = true
				}

				// On a clone: down has its client ignore errors that matter below.
				err = down(ctx, p, c.Clone(), downArgs{
					Volumes:      true,
					Timeout:      2 * time.Minute,
					Workers:      g.Workers,
					Debug:        g.Debug,
					Writer:       cmd.Root().ErrWriter,
					Reverse:      true,
					NoHealthd:    !healthdInUseByProject(gc, p),
					NoDNS:        p.ClientConfig.DNS.Disabled,
					ReportErrors: true,
				})
				if err != nil {
					return err
				}
			}

			if sys == nil && slices.ContainsFunc(imageFiles, isGlobal) {
				sys, err = gc.EnsureProject(gc.GlobalProject(), client.EnsureProjectWithCreate())
				if err != nil {
					c.LogError("Creating the global project", "error", err)
					return errLogged.Wrap(err)
				}
			}

			for _, image := range imageFiles {
				target := c
				if image.Global {
					target = sys
				}

				err = importBackupImage(ctx, target, dir, image, cmd.Root().Writer)
				if err != nil {
					c.LogError("Restoring the images", "error", err)
					return errLogged.Wrap(err)
				}

				// The cache serves every project, so it is not for a restricted certificate to fill.
				cache := gc.ImageCache()
				if !image.Global || cache == nil || gc.Restricted() {
					continue
				}

				cached := image
				cached.Aliases = make([]string, 0, len(image.Aliases))
				for _, alias := range image.Aliases {
					cached.Aliases = append(cached.Aliases, client.ImageCacheAlias(alias, image.Architecture))
				}

				err = importBackupImage(ctx, cache, dir, cached, io.Discard)
				if err != nil {
					c.LogError("Restoring the images into the cache", "error", err)
					return errLogged.Wrap(err)
				}
			}

			var progress *progressRenderer
			if !g.Debug {
				progress = newProgressRenderer(cmd.Root().ErrWriter, progressMode(ctx), noColor(ctx), "restore")
				progress.Start(ctx, c)
				defer progress.Stop(c)
			}

			if dir != "" {
				for _, v := range volumes {
					i := slices.IndexFunc(volumeFiles, func(f backupVolumeFile) bool { return f.Volume == v.IncusName() })

					err = importBackupVolume(ctx, v, filepath.Join(dir, volumeFiles[i].Files[0]))
					if err != nil {
						c.LogError("Restoring the volumes", "error", err)
						return errLogged.Wrap(err)
					}
				}

				return nil
			}

			stack := client.NewStack(c, client.StackWorkers(g.Workers))
			for _, v := range volumes {
				stack.Add(v)
			}

			// A volume that is missing is created by the restore.
			c.IgnoreError(client.ActionEnsure, client.ErrNotFound)

			err = stack.ForAction(client.ActionEnsure).Run(ctx, client.ActionEnsure)
			if err != nil {
				c.LogError("Ensuring resources", "error", err)
				return errLogged.Wrap(err)
			}

			err = stack.ForAction(client.ActionRestore).Run(ctx, client.ActionRestore, client.OptionBackup(bc, backupConfig))
			if err != nil {
				c.LogError("Restoring resources", "error", err)
				return errLogged.Wrap(err)
			}

			return nil
		},
	}
}

// existingVolumes returns the project's volumes that exist, by Incus name.
func existingVolumes(ctx context.Context, p *project.Project, c *client.Client) (map[string]*client.StorageVolume, error) {
	resources, err := p.Resources(ctx, c)
	if err != nil {
		return nil, err
	}

	volumes := map[string]*client.StorageVolume{}
	for _, res := range resources {
		for _, r := range res {
			v, ok := r.(*client.StorageVolume)
			if !ok {
				continue
			}

			err = client.RunAction(ctx, v, client.ActionEnsure)
			if errors.Is(err, client.ErrNotFound) {
				continue
			}
			if err != nil {
				return nil, err
			}

			volumes[v.IncusName()] = v
		}
	}

	return volumes, nil
}

// importBackupVolume creates a volume from an exported tarball.
func importBackupVolume(ctx context.Context, v *client.StorageVolume, path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()

	return v.Import(ctx, f)
}

// importBackupImage loads an exported image into the project of c.
func importBackupImage(ctx context.Context, c *client.Client, dir string, image backupImageFile, w io.Writer) error {
	meta, err := os.Open(filepath.Join(dir, image.Files[0]))
	if err != nil {
		return err
	}
	defer func() { _ = meta.Close() }()

	// Not an *os.File: a nil one in the interface would not read as nil.
	var rootfs io.Reader
	if len(image.Files) > 1 {
		f, err := os.Open(filepath.Join(dir, image.Files[1]))
		if err != nil {
			return err
		}
		defer func() { _ = f.Close() }()

		rootfs = f
	}

	uploaded, err := client.ImportImage(ctx, c, image.ImageExport, meta, rootfs)
	if err != nil {
		return err
	}

	verb := "Restored"
	if !uploaded {
		verb = "Already have"
	}

	_, err = fmt.Fprintf(w, "%s image %s\n", verb, strings.Join(image.Aliases, ", "))

	return err
}

// splitBackupArgs separates a leading timestamp from the service names. An
// argument only counts as a timestamp when a run carries it, so a service
// named like one still resolves.
func splitBackupArgs(manifests []backupManifest, args []string) (string, []string) {
	if len(args) == 0 {
		return "", nil
	}

	for _, m := range manifests {
		if m.Timestamp == args[0] {
			return args[0], args[1:]
		}
	}

	return "", args
}

// restorableVolumes returns the volumes among the backed up names, narrowed to
// only when any were given.
func restorableVolumes(backed []string, resources map[string][]client.Resource, only []string) []*client.StorageVolume {
	volumes := []*client.StorageVolume{}
	for _, res := range resources {
		for _, r := range res {
			v, ok := r.(*client.StorageVolume)
			if !ok || v.Config.HostPath != "" || !slices.Contains(backed, r.IncusName()) {
				continue
			}

			if len(only) > 0 && !slices.Contains(only, r.Name()) && !slices.Contains(only, r.IncusName()) {
				continue
			}

			if slices.Contains(volumes, v) {
				continue
			}

			volumes = append(volumes, v)
		}
	}

	return volumes
}

// runningInstances returns the in-scope instances that are still up.
func runningInstances(ctx context.Context, p *project.Project, c *client.Client, services []string) ([]string, error) {
	resources, err := p.Resources(ctx, c)
	if err != nil {
		return nil, err
	}

	instances := filterResources(p, resources, filterResourcesArgs{
		OnlyServices: services,
		IncludeKinds: []client.Kind{client.KindInstance},
	})

	running := []string{}
	for _, res := range instances {
		for _, r := range res {
			i, ok := r.(*client.Instance)
			if !ok {
				continue
			}

			err := client.RunAction(ctx, i, client.ActionEnsure)
			if errors.Is(err, client.ErrNotFound) {
				continue
			}
			if err != nil {
				return nil, err
			}

			if i.Running() {
				running = append(running, i.IncusName())
			}
		}
	}

	return running, nil
}
