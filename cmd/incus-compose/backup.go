package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"time"

	incusApi "github.com/lxc/incus/v7/shared/api"
	"github.com/urfave/cli/v3"

	"github.com/lxc/incus-compose/client"
	"github.com/lxc/incus-compose/project"
)

// backupManifest represents a single backup run.
type backupManifest struct {
	Timestamp string                `json:"timestamp"`
	Name      string                `json:"name"`
	Volumes   []client.BackupVolume `json:"volumes"`

	// Size is read back from the volumes at list time, never written.
	Size int64 `json:"size,omitempty"`
}

const (
	backupManifestVolume = client.BackupVolumePrefix + "manifest"

	// backupProjectSuffix names the Incus project a compose project backs up into.
	backupProjectSuffix = "-backup"
)

func newBackupCommand(g *globalFlags) *cli.Command {
	return &cli.Command{
		Name:     "backup",
		Usage:    "Snapshot project data volumes into a backup project, or move them as files",
		Category: "extensions",
		Commands: []*cli.Command{
			newBackupCreateCommand(g),
			newBackupListCommand(g),
			newBackupVerifyCommand(g),
			newBackupRestoreCommand(g),
			newBackupExportCommand(g),
			newBackupDeleteCommand(g),
		},
	}
}

// backupPoolFlag is the pool override every backup subcommand takes.
func backupPoolFlag(pool *string) cli.Flag {
	return &cli.StringFlag{
		Name:        "pool",
		Usage:       "Storage pool for backup volumes (overrides x-incus-compose.backup.pool)",
		Sources:     cli.EnvVars("INCUS_COMPOSE_BACKUP_POOL"),
		Destination: pool,
	}
}

// resolveBackupConfig fills the compose file's backup config from the flags and
// the project's defaults. Timestamp and Name are the caller's to set.
func resolveBackupConfig(pool string, p *project.Project, c *client.Client) client.BackupConfig {
	cfg := p.ClientConfig.Backup

	if pool != "" {
		cfg.Pool = pool
	}

	if cfg.Pool == "" {
		cfg.Pool = c.Config().DefaultStoragePool
	}

	if cfg.MetaVolume == "" {
		cfg.MetaVolume = backupManifestVolume
	}

	return cfg
}

// backupClient opens the project a compose project's backups live in. It
// does not create it: only backup create may, and the rest have nothing to say
// about a project that has never been backed up.
func backupClient(gc *client.GlobalClient, project string) (*client.Client, error) {
	bc, err := gc.EnsureProject(project + backupProjectSuffix)
	if err != nil {
		return nil, err
	}

	err = bc.Open()
	if err != nil {
		return nil, err
	}

	return bc, nil
}

// readBackupManifests returns every recorded run, newest first. A project or
// manifest volume that is not there yet reads as no runs.
func readBackupManifests(ctx context.Context, bc *client.Client, cfg client.BackupConfig) ([]backupManifest, error) {
	rBMVol, err := bc.Resource(client.KindStorageVolume, cfg.MetaVolume, &client.StorageVolumeConfig{Pool: cfg.Pool})
	if err != nil {
		return nil, err
	}

	err = client.RunAction(ctx, rBMVol, client.ActionEnsure)
	if errors.Is(err, client.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	bMVol, ok := rBMVol.(*client.StorageVolume)
	if !ok {
		return nil, client.ErrUnknownResource.WithText("while converting a backup resource to a StorageVolume")
	}

	sc, err := bMVol.SFTP(ctx)
	if err != nil {
		return nil, err
	}
	defer bc.WarnError(sc.Close, "Failed to close an SFTP connection")

	entries, err := sc.ReadDir("/")
	if err != nil {
		return nil, err
	}

	manifests := []backupManifest{}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}

		f, err := sc.Open(entry.Name())
		if err != nil {
			return nil, err
		}

		m := backupManifest{}
		err = json.NewDecoder(f).Decode(&m)
		_ = f.Close()
		if err != nil {
			return nil, fmt.Errorf("decoding the backup manifest %s: %w", entry.Name(), err)
		}

		manifests = append(manifests, m)
	}

	sortBackupList(manifests)

	return manifests, nil
}

// pickBackupManifest returns the run the timestamp names, or the newest one
// when it is empty.
func pickBackupManifest(manifests []backupManifest, timestamp string) (backupManifest, error) {
	if len(manifests) == 0 {
		return backupManifest{}, errors.New("no backups found")
	}

	if timestamp == "" {
		return manifests[0], nil
	}

	for _, m := range manifests {
		if m.Timestamp == timestamp {
			return m, nil
		}
	}

	return backupManifest{}, fmt.Errorf("no backup at %s", timestamp)
}

// pickBackupManifestByName returns the single run carrying name.
func pickBackupManifestByName(manifests []backupManifest, name string) (backupManifest, error) {
	if name == "" {
		return backupManifest{}, errBackupNameRequired
	}

	if len(manifests) == 0 {
		return backupManifest{}, fmt.Errorf("no backups found: %w", client.ErrBackupNotFound)
	}

	var matched []backupManifest
	for _, m := range manifests {
		if m.Name == name {
			matched = append(matched, m)
		}
	}

	if len(matched) == 0 {
		return backupManifest{}, fmt.Errorf("no backup named %q: %w", name, client.ErrBackupNotFound)
	}
	if len(matched) > 1 {
		return backupManifest{}, fmt.Errorf("%q: %w", name, errBackupNameAmbiguous)
	}

	return matched[0], nil
}

// backupCreateArgs holds the backupCreate() options.
type backupCreateArgs struct {
	Services []string
	Live     bool

	// Config names the run; its timestamp is set here.
	Config  client.BackupConfig
	Workers int
	Debug   bool
	Writer  io.Writer

	// Progress is an outer command's renderer; nil starts one of its own.
	Progress *progressRenderer

	// Recorded, when set, runs once the backup is complete, while the services
	// start again. The backup's lock is held for as long as it takes.
	Recorded func(bc *client.Client, m backupManifest) error
}

// backupServiceStates splits the services in scope into those that run and those
// that are stopped. A job that is done is neither, nor is a service without
// instances.
func backupServiceStates(ctx context.Context, p *project.Project, c *client.Client, resources map[string][]client.Resource, services []string) (running, stopped []string, err error) {
	conn, err := c.Connection()
	if err != nil {
		return nil, nil, err
	}

	instances, err := conn.GetInstances(ctx, c.IncusProject(), nil)
	if err != nil {
		return nil, nil, err
	}

	isStopped := map[string]bool{}
	for _, inst := range instances {
		isStopped[inst.Name] = inst.StatusCode == incusApi.Stopped
	}

	for service, res := range resources {
		_, ok := p.Services[service]
		if !ok || (len(services) > 0 && !slices.Contains(services, service)) {
			continue
		}

		up, down := false, false
		for _, r := range res {
			inst, ok := r.(*client.Instance)
			if !ok {
				continue
			}

			instStopped, exists := isStopped[inst.IncusName()]
			switch {
			case !exists:
			case !instStopped:
				up = true
			case !inst.Config.Job:
				down = true
			}
		}

		switch {
		case up:
			running = append(running, service)
		case down:
			stopped = append(stopped, service)
		}
	}

	return running, stopped, nil
}

// backupCreate takes a backup and returns its manifest, which has no timestamp
// when there was no volume to back up. A failing Recorded still returns it.
func backupCreate(ctx context.Context, p *project.Project, c *client.Client, args backupCreateArgs) (backupManifest, error) {
	args.Config.Timestamp = time.Now().UTC().Format(time.RFC3339Nano)

	bc, err := c.Global().EnsureProject(
		c.Project()+backupProjectSuffix,
		client.EnsureProjectWithCreate(),
		client.EnsureProjectWithConfig(map[string]string{"restricted": "false"}),
	)
	if err != nil {
		c.LogError("Ensuring the backup project", "project", c.Project()+backupProjectSuffix, "error", err)
		return backupManifest{}, errLogged.Wrap(err)
	}
	err = bc.Open()
	if err != nil {
		c.LogError("Opening the backup client", "error", err)
		return backupManifest{}, errLogged.Wrap(err)
	}
	defer func() { _ = bc.Done() }()

	bMVol, err := client.BackupManifestVolume(ctx, bc, args.Config)
	if err != nil {
		c.LogError("Opening the backup manifest volume", "error", err)
		return backupManifest{}, errLogged.Wrap(err)
	}

	sc, err := bMVol.SFTP(ctx)
	if err != nil {
		c.LogError("Opening an SFTP client", "error", err)
		return backupManifest{}, errLogged.Wrap(err)
	}

	lock, err := client.BackupLock(ctx, bc, sc, args.Config, 1*time.Minute, "metadata.lock")
	if err != nil {
		c.LogError("Failed to lock metadata", "error", err)
		c.WarnError(sc.Close, "Failed to close the metadata lock sFTP connection")
		return backupManifest{}, errLogged.Wrap(err)
	}
	defer func() {
		c.WarnError(lock.Unlock, "Failed to release the metadata lock")
		c.WarnError(sc.Close, "Failed to close the metadata lock sFTP connection")
	}()

	if args.Config.Name != "" {
		manifests, err := readBackupManifests(ctx, bc, args.Config)
		if err != nil {
			c.LogError("Reading the backup manifests", "error", err)
			return backupManifest{}, errLogged.Wrap(err)
		}

		for _, m := range manifests {
			if m.Name == args.Config.Name {
				err = fmt.Errorf("backup named %q already exists", args.Config.Name)
				c.LogError("Validating backup name", "name", args.Config.Name, "error", err)
				return backupManifest{}, errLogged.Wrap(err)
			}
		}
	}

	resources, err := p.Resources(ctx, c)
	if err != nil {
		c.LogError("Getting project resources", "error", err)
		return backupManifest{}, errLogged.Wrap(err)
	}

	// Before filterResources, which drops the instances from resources.
	var running, stopped []string
	if !args.Live {
		running, stopped, err = backupServiceStates(ctx, p, c, resources, args.Services)
		if err != nil {
			c.LogError("Getting the state of the services", "error", err)
			return backupManifest{}, errLogged.Wrap(err)
		}
	}

	myResources := filterResources(p, resources, filterResourcesArgs{
		OnlyServices: args.Services,
		IncludeKinds: []client.Kind{client.KindStorageVolume},
	})

	// A seeded bind mount is a copy of a host directory, which is its source.
	for service, res := range myResources {
		res = slices.DeleteFunc(slices.Clone(res), func(r client.Resource) bool {
			v, ok := r.(*client.StorageVolume)

			return ok && v.Config.HostPath != ""
		})

		myResources[service] = res
		if len(res) == 0 {
			delete(myResources, service)
		}
	}

	if len(myResources) == 0 {
		c.LogWarn("No volumes to backup found")
		return backupManifest{}, nil
	}

	progress := args.Progress
	if progress == nil && !args.Debug {
		progress = newProgressRenderer(args.Writer, progressMode(ctx), noColor(ctx), "backup")
		progress.StartGlobal(ctx, c.Global())
		defer progress.StopGlobal(c.Global())
	}

	startClient := c.Clone()

	// Naming services keeps start from waiting for healthy dependencies, so only
	// do it when some have to stay stopped.
	services := args.Services
	if len(stopped) > 0 {
		services = running
	}

	restart := func() {}
	if len(running) > 0 {
		restart = sync.OnceFunc(func() {
			err := start(ctx, p, startClient, startArgs{
				Services: services,
				Timeout:  2 * time.Minute,
				Workers:  args.Workers,
				Debug:    args.Debug,
				Writer:   args.Writer,
				Progress: progress,
			})
			if err != nil {
				c.LogWarn("Restarting services after backup", "error", err)
			}
		})

		// Deferred so a backup that fails does not leave the services stopped.
		defer restart()

		err = stop(ctx, p, c.Clone(), stopArgs{
			Services: services,
			NoDeps:   true,
			Timeout:  2 * time.Minute,
			Workers:  args.Workers,
			Debug:    args.Debug,
			Writer:   args.Writer,
			Reverse:  true,
			Progress: progress,
		})
		if err != nil {
			c.LogError("Stopping services for backup", "error", err)
			return backupManifest{}, err
		}
	}

	if progress != nil {
		progress.Attach(c)
	}

	order, err := p.ServiceOrder(false)
	if err != nil {
		c.LogError("Getting the service dependency order", "error", err)
		return backupManifest{}, errLogged.Wrap(err)
	}

	stack := client.NewStack(c, client.StackWorkers(args.Workers))
	stack.AddOrdered(order, myResources)

	c.LogDebug("Ensure", "resources", stack.All())

	before := c.Resources()

	err = stack.ForAction(client.ActionEnsure).Run(ctx, client.ActionEnsure)
	if err != nil {
		c.LogError("Ensuring resources", "error", err)
		return backupManifest{}, errLogged.Wrap(err)
	}

	// Volumes an instance carries are named by the instance, not the compose file.
	stack.Add(discoveredResources(before, c.Resources(), nil)...)

	ensuredFilter := func(r client.Resource) bool { return r.IsEnsured() }

	err = stack.ForActionF(client.ActionBackup, ensuredFilter).Run(ctx, client.ActionBackup, client.OptionBackup(bc, args.Config))
	if err != nil {
		c.LogError("Backing up resources", "error", err)
		return backupManifest{}, errLogged.Wrap(err)
	}

	m := backupManifest{
		Name:      args.Config.Name,
		Timestamp: args.Config.Timestamp,
		Volumes:   []client.BackupVolume{},
	}
	for _, res := range myResources {
		for _, r := range res {
			if r.Kind() != client.KindStorageVolume {
				continue
			}

			v, ok := r.(*client.StorageVolume)
			if !ok {
				continue
			}

			m.Volumes = append(m.Volumes, v.BackupEntry(args.Config, bc.IncusProject()))
		}
	}

	data, err := json.MarshalIndent(&m, "", "  ")
	if err != nil {
		c.LogError("Failed to marshal the backup manifest", "error", err)
		return backupManifest{}, errLogged.Wrap(err)
	}

	err = client.BackupWriteManifest(ctx, bc, args.Config, data)
	if err != nil {
		c.LogError("Failed to write the backup manifest", "error", err)
		return backupManifest{}, errLogged.Wrap(err)
	}

	if args.Recorded == nil {
		return m, nil
	}

	wg := sync.WaitGroup{}
	wg.Go(restart)
	err = args.Recorded(bc, m)
	wg.Wait()

	return m, err
}

func newBackupCreateCommand(g *globalFlags) *cli.Command {
	var backupName string
	var live bool
	var services []string
	var pool string

	return &cli.Command{
		Name:      "create",
		Usage:     "Create a backup of project volumes",
		ArgsUsage: "[SERVICE...]",
		Arguments: []cli.Argument{
			&cli.StringArgs{Name: "service", Max: -1, Destination: &services},
		},
		ShellComplete: completeService(g),
		Flags: []cli.Flag{
			&cli.StringFlag{
				Name:        "name",
				Usage:       "Name for this backup",
				Destination: &backupName,
			},
			&cli.BoolFlag{
				Name:        "live",
				Usage:       "Snapshot volumes while services are running (crash-consistent)",
				Destination: &live,
			},
			backupPoolFlag(&pool),
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			p, c, err := loadProject(ctx, g, client.EnsureProjectWithCreate())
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
			if backupName != "" {
				backupConfig.Name = backupName
			}
			adoptStoragePool(g, c)

			_, err = backupCreate(ctx, p, c, backupCreateArgs{
				Services: services,
				Live:     live,
				Config:   backupConfig,
				Workers:  g.Workers,
				Debug:    g.Debug,
				Writer:   cmd.Root().ErrWriter,
			})

			return err
		},
	}
}
