package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/urfave/cli/v3"

	"github.com/lxc/incus-compose/client"
	"github.com/lxc/incus-compose/internal/progress"
	"github.com/lxc/incus-compose/project"
)

func newBackupExportCommand(g *globalFlags) *cli.Command {
	var dir string
	var overwrite bool
	var name string
	var withImages bool
	var live bool
	var pool string
	var services []string

	return &cli.Command{
		Name:      "export",
		Usage:     "Write a backup, and the project's images, to a directory",
		ArgsUsage: "[SERVICE...]",
		Arguments: []cli.Argument{
			&cli.StringArgs{Name: "service", Max: -1, Destination: &services},
		},
		ShellComplete: completeService(g),
		Flags: []cli.Flag{
			&cli.StringFlag{
				Name:        "directory",
				Aliases:     []string{"d"},
				Usage:       "Directory to write to, which must be empty or missing without --overwrite",
				Required:    true,
				TakesFile:   true,
				Destination: &dir,
				Sources:     cli.EnvVars("INCUS_COMPOSE_BACKUP_EXPORT_DIRECTORY"),
			},
			&cli.BoolFlag{
				Name:        "overwrite",
				Usage:       "Replace the export already in the directory",
				Destination: &overwrite,
			},
			&cli.StringFlag{
				Name:        "name",
				Usage:       "Export this backup instead of taking a temporary one",
				Destination: &name,
			},
			&cli.BoolFlag{
				Name:        "images",
				Usage:       "Export the project's images too, and those of the sidecars and the run helper",
				Destination: &withImages,
				Sources:     cli.EnvVars("INCUS_COMPOSE_BACKUP_EXPORT_IMAGES"),
			},
			&cli.BoolFlag{
				Name:        "live",
				Usage:       "Snapshot volumes while services are running (crash-consistent)",
				Destination: &live,
			},
			backupPoolFlag(&pool),
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			if name != "" && (len(services) > 0 || live) {
				return errors.New("--name exports a backup as it was taken, it goes with neither services nor --live")
			}

			err := os.MkdirAll(dir, 0o700)
			if err != nil {
				return err
			}

			entries, err := os.ReadDir(dir)
			if err != nil {
				return err
			}
			if len(entries) > 0 && !overwrite {
				return fmt.Errorf("%s is not empty, pass --overwrite to replace the export in it", dir)
			}

			// Read now, so one that is not understood stops this before the backup.
			old, err := exportedFiles(dir)
			if err != nil {
				return err
			}

			// A run that was killed leaves its staging directory behind.
			staging := filepath.Join(dir, ".incus-compose-export")
			err = os.RemoveAll(staging)
			if err != nil {
				return err
			}

			err = os.Mkdir(staging, 0o700)
			if err != nil {
				return err
			}
			defer func() { _ = os.RemoveAll(staging) }()

			p, c, err := loadProject(ctx, g)
			if err != nil {
				return err
			}

			err = c.Open()
			if err != nil {
				c.LogError("Opening the project client", "error", err)
				return errLogged.Wrap(err)
			}
			defer func() { _ = c.Done() }()

			backupConfig := resolveBackupConfig(pool, p, c)
			adoptStoragePool(g, c)

			// Before the backup, which stops the services: a missing image fails early.
			images := []*client.ImageExport{}
			tools := []*client.ImageExport{}
			sys := c
			if withImages {
				aliases, err := projectImageAliases(ctx, p, c, services)
				if err != nil {
					c.LogError("Finding the project's images", "error", err)
					return errLogged.Wrap(err)
				}

				images, err = client.ProjectImages(ctx, c, aliases)
				if err != nil {
					c.LogError("Reading the project's images", "error", err)
					return errLogged.Wrap(err)
				}

				// Fetched, as `up` has no use for the run helper and leaves it missing.
				toolAliases, err := downloadTools(ctx, c)
				if err != nil {
					c.LogWarn("The export lacks sidecar or helper images", "error", err)
				}

				// A sidecar with `scope: project` is among the project's images already.
				toolAliases = slices.DeleteFunc(toolAliases, func(alias string) bool { return slices.Contains(aliases, alias) })

				if len(toolAliases) > 0 {
					sys, err = c.Global().EnsureProject(c.Global().GlobalProject())
					if err != nil {
						c.LogError("Getting the global project", "error", err)
						return errLogged.Wrap(err)
					}

					tools, err = client.ProjectImages(ctx, sys, toolAliases)
					if err != nil {
						c.LogError("Reading the sidecar and helper images", "error", err)
						return errLogged.Wrap(err)
					}
				}
			}

			var renderer *progressRenderer
			if !g.Debug {
				renderer = newProgressRenderer(cmd.Root().ErrWriter, progressMode(ctx), noColor(ctx), "export")
				renderer.StartGlobal(ctx, c.Global())
				defer renderer.StopGlobal(c.Global())
			}

			exported := 0
			exportVolumes := func(bc *client.Client, m backupManifest) error {
				exported, err = exportBackupVolumes(ctx, bc, m, staging, renderer)
				if err != nil {
					c.LogError("Exporting the volumes", "error", err)
					return errLogged.Wrap(err)
				}

				return nil
			}

			if name == "" {
				m, err := backupCreate(ctx, p, c, backupCreateArgs{
					Services: services,
					Live:     live,
					Config:   backupConfig,
					Workers:  g.Workers,
					Debug:    g.Debug,
					Writer:   cmd.Root().ErrWriter,
					Progress: renderer,
					Recorded: exportVolumes,
				})

				if m.Timestamp != "" {
					bc, bcErr := backupClient(c.Global(), c.Project())
					if bcErr == nil {
						bcErr = deleteBackupRun(context.WithoutCancel(ctx), bc, m, backupConfig)
						_ = bc.Done()
					}
					if bcErr != nil {
						c.LogError("Deleting the temporary backup", "timestamp", m.Timestamp, "error", bcErr)
						err = errors.Join(err, errLogged.Wrap(bcErr))
					}
				}

				if err != nil {
					return err
				}
			} else {
				bc, err := backupClient(c.Global(), c.Project())
				if err != nil {
					c.LogError("Getting the backup project", "error", err)
					return errLogged.Wrap(err)
				}
				defer func() { _ = bc.Done() }()

				manifests, err := readBackupManifests(ctx, bc, backupConfig)
				if err != nil {
					c.LogError("Reading the backup manifests", "error", err)
					return errLogged.Wrap(err)
				}

				m, err := pickBackupManifestByName(manifests, name)
				if err != nil {
					c.LogError("Finding the backup", "error", err)
					return errLogged.Wrap(err)
				}

				err = exportVolumes(bc, m)
				if err != nil {
					return err
				}
			}

			err = exportBackupImages(ctx, c, images, false, staging, renderer)
			if err != nil {
				c.LogError("Exporting the images", "error", err)
				return errLogged.Wrap(err)
			}

			err = exportBackupImages(ctx, sys, tools, true, staging, renderer)
			if err != nil {
				c.LogError("Exporting the sidecar and helper images", "error", err)
				return errLogged.Wrap(err)
			}

			err = replaceExport(staging, dir, old)
			if err != nil {
				c.LogError("Moving the export into place", "directory", dir, "error", err)
				return errLogged.Wrap(err)
			}

			if renderer != nil {
				renderer.StopGlobal(c.Global())
			}

			_, err = fmt.Fprintf(cmd.Root().Writer, "Exported %d volume(s) and %d image(s) to %s\n", exported, len(images)+len(tools), dir)

			return err
		},
	}
}

// projectImageAliases returns the aliases the services run from, plus those of
// the sidecars living in the project itself.
func projectImageAliases(ctx context.Context, p *project.Project, c *client.Client, services []string) ([]string, error) {
	resources, err := p.Resources(ctx, c)
	if err != nil {
		return nil, err
	}

	aliases := []string{}
	for _, res := range filterResources(p, resources, filterResourcesArgs{
		OnlyServices: services,
		IncludeKinds: []client.Kind{client.KindImage},
	}) {
		for _, r := range res {
			aliases = append(aliases, r.IncusName())
		}
	}

	for _, resolve := range []func(*project.Project, *client.Client) (*client.Client, *client.Instance, error){healthdResolve, dnsResolve} {
		sc, sidecar, err := resolve(p, c)
		if err != nil || sc.IncusProject() != c.IncusProject() {
			c.LogDebug("No sidecar in the project", "error", err)
			continue
		}

		err = client.RunAction(ctx, sidecar, client.ActionEnsure)
		if err != nil {
			return nil, err
		}

		alias := sidecar.State().IncusInstance.Config["user.image_alias"]
		if alias != "" {
			aliases = append(aliases, alias)
		}
	}

	slices.Sort(aliases)

	return slices.Compact(aliases), nil
}

// exportProgress shows an export's progress under id.
func exportProgress(renderer *progressRenderer, id string) func(client.Progress) {
	return func(p client.Progress) {
		renderer.report(progress.Event{
			ID:         id,
			Status:     progress.Working,
			Text:       "Exporting",
			Details:    p.Text,
			Percent:    max(p.Percent, 0),
			HasPercent: p.Percent >= 0,
		})
	}
}

// exportBackupVolumes writes the volumes of a run to dir, each with its
// description, and returns how many there were.
func exportBackupVolumes(ctx context.Context, bc *client.Client, m backupManifest, dir string, renderer *progressRenderer) (int, error) {
	done := []string{}

	for _, v := range m.Volumes {
		// Services sharing a volume each list it.
		if slices.Contains(done, v.Source.Name) {
			continue
		}
		done = append(done, v.Source.Name)

		id := "export " + v.Source.Name
		base := backupVolumeFilePrefix + v.Source.Name
		file := base + ".tar.gz"
		sum := sha256.New()

		err := writeBackupFile(filepath.Join(dir, file), sum, func(w io.Writer) error {
			return client.BackupExportVolume(ctx, bc, v.Backup, m.Timestamp, w, exportProgress(renderer, id))
		})
		if err != nil {
			renderer.report(progress.Event{ID: id, Status: progress.Error, Text: "Error", Details: err.Error()})
			return 0, err
		}

		meta, err := json.MarshalIndent(backupVolumeFile{
			Volume:    v.Source.Name,
			Project:   v.Source.Project,
			Pool:      v.Source.Pool,
			Timestamp: m.Timestamp,
			Name:      m.Name,
			Files:     []string{file},
			SHA256:    hex.EncodeToString(sum.Sum(nil)),
		}, "", "  ")
		if err != nil {
			return 0, err
		}

		err = os.WriteFile(filepath.Join(dir, base+backupMetaFileSuffix), meta, 0o600)
		if err != nil {
			return 0, err
		}

		renderer.report(progress.Event{ID: id, Status: progress.Done, Text: "Exported"})
	}

	return len(done), nil
}

// exportBackupImages writes the images to dir, each with its description, which
// says whether c is the global project.
func exportBackupImages(ctx context.Context, c *client.Client, images []*client.ImageExport, global bool, dir string, renderer *progressRenderer) error {
	conn, err := c.Connection()
	if err != nil {
		return err
	}

	for _, image := range images {
		// The fingerprint keeps two aliases that sanitize to one name apart.
		base := backupImageFilePrefix + client.SanitizeIncusName(image.Aliases[0], client.MaxIncusNameLen) + "-" + image.Fingerprint[:12]
		id := "export " + image.Aliases[0]
		files := []string{}
		sum := sha256.New()
		// One counter over both files, as the image's size covers them.
		counter := client.NewProgressWriter(io.Discard, image.Size, exportProgress(renderer, id))

		renderer.report(progress.Event{ID: id, Status: progress.Working, Text: "Exporting"})

		err = conn.ExportImage(ctx, c.IncusProject(), image.Fingerprint, func(field string, filename string, content io.Reader) error {
			// Incus names the files after the fingerprint; what follows it is the extension.
			_, ext, _ := strings.Cut(filepath.Base(filename), image.Fingerprint)

			file := base + ext
			if strings.HasPrefix(field, "rootfs") {
				file = base + ".rootfs" + ext
			}
			files = append(files, file)

			return writeBackupFile(filepath.Join(dir, file), sum, func(w io.Writer) error {
				_, err := io.Copy(io.MultiWriter(w, counter), content)

				return err
			})
		})
		if err != nil {
			renderer.report(progress.Event{ID: id, Status: progress.Error, Text: "Error", Details: err.Error()})
			return fmt.Errorf("exporting image %s: %w", image.Aliases[0], err)
		}

		image.SHA256 = hex.EncodeToString(sum.Sum(nil))

		meta, err := json.MarshalIndent(backupImageFile{ImageExport: *image, Global: global, Files: files}, "", "  ")
		if err != nil {
			return err
		}

		err = os.WriteFile(filepath.Join(dir, base+backupMetaFileSuffix), meta, 0o600)
		if err != nil {
			return err
		}

		renderer.report(progress.Event{ID: id, Status: progress.Done, Text: "Exported"})
	}

	return nil
}
