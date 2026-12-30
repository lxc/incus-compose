package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"time"

	"github.com/lxc/incus-compose/client"
	"github.com/lxc/incus-compose/project"
)

const watchEnsureBackoff = 500 * time.Millisecond

type watchArgs struct {
	Services          []string
	NoDeps            bool
	Scale             map[string]int
	Timeout           time.Duration
	DependencyTimeout time.Duration
	Options           []client.Option
	Workers           int
	Debug             bool
	Quiet             bool
	Builder           string
	Pull              client.PullMode
	Writer            io.Writer
}

func watchResources(ctx context.Context, p *project.Project, c *client.Client, scale map[string]int) (map[string][]client.Resource, error) {
	return p.Resources(ctx, c, project.ResourcesScale(scale), project.ResourcesKeepSurplus())
}

// watchDrifted returns the selected services whose instances already differ
// from the compose file.
func watchDrifted(ctx context.Context, p *project.Project, c *client.Client, args watchArgs) (drifted map[string]bool, retErr error) {
	clone := c.Clone()
	defer func() {
		retErr = errors.Join(retErr, c.Detach(clone))
	}()

	resources, err := watchResources(ctx, p, clone, args.Scale)
	if err != nil {
		return nil, err
	}

	drifted = map[string]bool{}
	for service, res := range filterResources(p, resources, filterResourcesArgs{OnlyServices: args.Services, WithDependencies: !args.NoDeps}) {
		for _, inst := range watchInstances(res, service) {
			err = client.RunAction(ctx, inst, client.ActionEnsure)
			if errors.Is(err, client.ErrNotFound) {
				continue
			}
			if err != nil {
				return nil, fmt.Errorf("%s: %w", inst.IncusName(), err)
			}
			if inst.ConfigChanged() {
				drifted[service] = true
			}
		}
	}
	return drifted, nil
}

// runWatchBatch applies a batch. A failure ends the work on that service only.
// It returns the services still to rehash, true when their restart is due too.
func runWatchBatch(ctx context.Context, p *project.Project, c *client.Client, batch watchBatch, args watchArgs) (pending map[string]bool, retErr error) {
	// Resource configs are cached; a fresh clone reads changed files without accumulating hooks.
	parent := c
	c = c.Clone()
	defer func() {
		retErr = errors.Join(retErr, parent.Detach(c))
	}()
	if args.Writer == nil {
		args.Writer = io.Discard
	}

	order, err := p.ServiceOrder(false)
	if err != nil {
		return batch.rehash, err
	}

	failed := map[string]bool{}
	var errs error

	// Built together: services sharing an image must not each force a build of it.
	if len(batch.rebuild) > 0 {
		err = rebuildWatchServices(ctx, p, c, batch.rebuild, args)
		if err != nil {
			errs = errors.Join(errs, fmt.Errorf("rebuilding services: %w", err))
			maps.Copy(failed, batch.rebuild)
		}
	}

	for _, service := range order {
		if failed[service] || len(batch.sync[service]) == 0 {
			continue
		}
		err = syncWatchService(ctx, p, c, service, sortedWatchSyncPaths(batch.sync[service]), args)
		if err != nil {
			errs = errors.Join(errs, fmt.Errorf("syncing service %s: %w", service, err))
			failed[service] = true
		}
	}

	restarted := map[string]bool{}
	for _, service := range order {
		if failed[service] || !batch.restart[service] {
			continue
		}
		err = restartWatchService(ctx, p, c, service, args)
		if err != nil {
			errs = errors.Join(errs, fmt.Errorf("restarting service %s: %w", service, err))
			failed[service] = true
			continue
		}
		restarted[service] = true
	}

	for _, exec := range batch.exec {
		service := exec.service
		if failed[service] {
			continue
		}
		err = execWatchHook(ctx, p, c, exec, args)
		if err != nil {
			errs = errors.Join(errs, fmt.Errorf("execing watch hook for service %s: %w", service, err))
			failed[service] = true
		}
	}

	if len(batch.volumes) > 0 {
		err = ensureWatchSeedVolumes(ctx, p, c, batch.volumes, args)
		if err != nil {
			errs = errors.Join(errs, fmt.Errorf("seeding volumes: %w", err))
		}
	}

	pending = map[string]bool{}
	for _, service := range slices.Sorted(maps.Keys(batch.rehash)) {
		if !failed[service] {
			err = rehashWatchService(ctx, p, c, service, args)
			if err == nil {
				continue
			}
			errs = errors.Join(errs, fmt.Errorf("updating the config hash of service %s: %w", service, err))
		}
		pending[service] = batch.restart[service] && !restarted[service]
	}
	return pending, errs
}

func syncWatchService(ctx context.Context, p *project.Project, c *client.Client, service string, mappings []client.InstanceSyncPath, args watchArgs) error {
	resources, err := watchResources(ctx, p, c, args.Scale)
	if err != nil {
		return err
	}
	instances := watchInstances(resources[service], service)
	if len(instances) == 0 {
		return fmt.Errorf("service %s has no instances", service)
	}

	var errs error
	for _, inst := range instances {
		err = client.RunAction(ctx, inst, client.ActionEnsure)
		if err == nil {
			err = inst.Sync(ctx, mappings)
		}
		if err != nil {
			errs = errors.Join(errs, fmt.Errorf("%s: %w", inst.IncusName(), err))
		}
	}
	return errs
}

func restartWatchService(ctx context.Context, p *project.Project, c *client.Client, service string, args watchArgs) error {
	var progress *progressRenderer
	if !args.Debug && !args.Quiet {
		progress = newProgressRenderer(args.Writer, progressMode(ctx), noColor(ctx), "restart")
		progress.StartGlobal(ctx, c.Global())
		defer progress.StopGlobal(c.Global())
	}

	stopC := c.Clone()
	err := stop(ctx, p, stopC, stopArgs{
		Services:    []string{service},
		NoDeps:      true,
		Timeout:     args.Timeout,
		Workers:     args.Workers,
		Debug:       args.Debug,
		Writer:      args.Writer,
		Reverse:     true,
		Scale:       args.Scale,
		KeepSurplus: true,
		Progress:    progress,
	})
	err = errors.Join(err, c.Detach(stopC))
	if err != nil {
		return err
	}

	startC := c.Clone()
	err = start(ctx, p, startC, startArgs{
		Services:    []string{service},
		WithDeps:    false,
		Timeout:     args.Timeout,
		Workers:     args.Workers,
		Debug:       args.Debug,
		Writer:      args.Writer,
		Scale:       args.Scale,
		KeepSurplus: true,
		Progress:    progress,
	})
	return errors.Join(err, c.Detach(startC))
}

func rehashWatchService(ctx context.Context, p *project.Project, c *client.Client, service string, args watchArgs) error {
	resources, err := watchResources(ctx, p, c, args.Scale)
	if err != nil {
		return err
	}

	var errs error
	for _, inst := range watchInstances(resources[service], service) {
		err = inst.StampConfigHash(ctx)
		if err != nil {
			errs = errors.Join(errs, fmt.Errorf("%s: %w", inst.IncusName(), err))
		}
	}
	return errs
}

func execWatchHook(ctx context.Context, p *project.Project, c *client.Client, exec watchExec, args watchArgs) error {
	resources, err := watchResources(ctx, p, c, args.Scale)
	if err != nil {
		return err
	}

	var errs error
	for _, inst := range watchInstances(resources[exec.service], exec.service) {
		err = client.RunAction(ctx, inst, client.ActionEnsure)
		if err == nil {
			err = inst.ExecPostRun(ctx, *exec.hook, args.Writer, args.Writer)
		}
		if err != nil {
			errs = errors.Join(errs, fmt.Errorf("%s: %w", inst.IncusName(), err))
		}
	}
	return errs
}

func ensureWatchSeedVolumes(ctx context.Context, p *project.Project, c *client.Client, names map[string]bool, args watchArgs) error {
	resources, err := watchResources(ctx, p, c, args.Scale)
	if err != nil {
		return err
	}

	var errs error
	for _, volume := range watchSeedVolumes(resources, names) {
		err = waitWatchBackoff(ctx, watchEnsureBackoff)
		if err != nil {
			return errors.Join(errs, err)
		}
		err = volume.Ensure(ctx)
		if err == nil && volume.Config.ImageResource != nil {
			err = waitWatchBackoff(ctx, watchEnsureBackoff)
		}
		if err == nil && volume.Config.ImageResource != nil {
			err = client.RunAction(ctx, volume.Config.ImageResource, client.ActionEnsure)
		}
		if err == nil {
			err = waitWatchBackoff(ctx, watchEnsureBackoff)
		}
		if err == nil {
			err = volume.Start(ctx)
		}
		if err == nil {
			continue
		}
		if ctx.Err() != nil {
			return errors.Join(errs, err)
		}
		errs = errors.Join(errs, fmt.Errorf("volume %s: %w", volume.IncusName(), err))
	}
	return errs
}

func waitWatchBackoff(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func rebuildWatchServices(ctx context.Context, p *project.Project, c *client.Client, forced map[string]bool, args watchArgs) (retErr error) {
	rc := c.Clone()
	defer func() {
		retErr = errors.Join(retErr, c.Detach(rc))
	}()
	rc.IgnoreError(client.ActionStart, client.ErrRunning)
	rc.IgnoreError(client.ActionStop, client.ErrNotRunning)
	err := rc.RegisterDNSWatcher()
	if err != nil {
		return err
	}

	// Before Resources: with --no-up nothing else has set the DNS defaults.
	dnsSubject := setDNSDefaults(ctx, p, rc, args.Timeout)

	resources, err := watchResources(ctx, p, rc, args.Scale)
	if err != nil {
		return err
	}
	services := slices.Sorted(maps.Keys(forced))
	filter := filterResourcesArgs{OnlyServices: services, WithDependencies: false}
	myResources := filterResources(p, resources, filter)
	order, err := p.ServiceOrder(false)
	if err != nil {
		return err
	}

	var progress *progressRenderer
	if !args.Debug && !args.Quiet {
		progress = newProgressRenderer(args.Writer, progressMode(ctx), noColor(ctx), "build")
		progress.Start(ctx, rc)
		defer progress.Stop(rc)
	}

	buildInfo := client.BuildInfo{Mode: client.BuildAuto, PreferredBuilder: args.Builder, Quiet: args.Quiet}
	startOptions := append([]client.Option{}, args.Options...)
	if len(args.Options) == 0 {
		if p.ClientConfig.Healthd.External {
			startOptions = append(startOptions, client.OptionExternalHealthd())
		} else {
			_, _, err = healthdResolve(p, rc)
			if err != nil {
				startOptions = append(startOptions, client.OptionNoHealthd())
			}
		}
	}
	startOptions = append(startOptions,
		client.OptionCreate(),
		client.OptionBuild(buildInfo),
		client.OptionTimeout(args.Timeout),
		client.OptionPullMode(args.Pull),
	)
	if args.DependencyTimeout > 0 {
		startOptions = append(startOptions, client.OptionDependencyTimeout(args.DependencyTimeout))
	}
	stack := client.NewStack(rc, client.StackWorkers(args.Workers), client.StackFailFast())
	stack.AddOrdered(order, myResources)

	forceInfo := buildInfo
	forceInfo.Mode = client.BuildForce
	err = buildImages(ctx, rc, myResources, forced, args.Workers, append(slices.Clone(startOptions), client.OptionBuild(forceInfo))...)
	if err != nil {
		return err
	}
	err = stack.ForAction(client.ActionEnsure).Run(ctx, client.ActionEnsure, startOptions...)
	if err != nil {
		return err
	}

	_, dropOverrides := staleInstances(myResources, forced)
	var stale []client.Resource
	for _, service := range services {
		for _, inst := range watchInstances(myResources[service], service) {
			stale = append(stale, inst)
		}
	}
	if len(stale) == 0 {
		return nil
	}

	myResources, stack, err = recreateStaleInstances(ctx, p, rc, recreateStaleArgs{
		Stale:         stale,
		DropOverrides: dropOverrides,
		Scale:         args.Scale,
		FilterArgs:    filter,
		Order:         order,
		Workers:       args.Workers,
		Timeout:       args.Timeout,
		StartUpdated:  true,
		StartOptions:  startOptions,
		KeepSurplus:   true,
		BackfillDNS:   !p.ClientConfig.DNS.Disabled,
		Pull:          args.Pull,
	})
	if err != nil {
		return err
	}

	stampDNSACLSubject(myResources, dnsSubject)

	startFilter := func(r client.Resource) bool { return r.IsEnsured() }
	return stack.ForActionF(client.ActionStart, startFilter).Run(ctx, client.ActionStart, startOptions...)
}
