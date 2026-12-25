package main

import (
	"context"
	"log/slog"
	"slices"
	"strings"

	incusapi "github.com/lxc/incus/v7/shared/api"
	incusutil "github.com/lxc/incus/v7/shared/util"

	"github.com/lxc/incus-compose/cmd/ic-healthd/checker"
	"github.com/lxc/incus-compose/ievent/enricher"
	"github.com/lxc/incus-compose/ievent/http"
	"github.com/lxc/incus-compose/ievent/iutil"
	"github.com/lxc/incus-compose/ievent/log"
	"github.com/lxc/incus-compose/shared"
)

// runner is a plugin that owns a goroutine. main starts each one and waits for
// it, which is what lets the shutdown order be written down in one place.
type runner interface {
	iutil.Plugin

	Run(ctx context.Context) error
}

// chain is the compiled-in list, in the order events travel it.
func chain(logger *slog.Logger, cfg *config) ([]iutil.Plugin, []runner) {
	plugins := []iutil.Plugin{}

	add := func(p iutil.Plugin) {
		plugins = append(plugins, p)
	}

	// TRACE adds a log position on either side of the enricher, so what a read
	// cost can be read off the pair.
	if cfg.Trace {
		add(log.New(logger, log.At("arrival"), log.Level("TRACE")))
	}

	add(enricher.New(logger,
		enricher.Project(serves(logger, cfg)),
		enricher.Instance(instanceServes(logger)),
		enricher.Metrics(cfg.Metrics),
	))

	if cfg.Trace {
		add(log.New(logger, log.At("enriched"), log.Level("TRACE")))
	}

	add(checker.New(logger,
		checker.Workers(cfg.Workers),
		checker.RestartWorkers(cfg.RestartWorkers),
		checker.Serveable(serveable(cfg)),
		checker.Metrics(cfg.Metrics),
	))
	add(http.New(logger, http.Listen(cfg.HTTPAddr), http.Metrics(cfg.Metrics), http.Token(cfg.HTTPToken)))

	runners := []runner{}

	for _, p := range plugins {
		r, ok := p.(runner)
		if ok {
			runners = append(runners, r)
		}
	}

	return plugins, runners
}

// serves decides which projects this daemon watches, as the enricher's sweep
// asks: an explicit list wins, else the marker opts a project in.
func serves(logger *slog.Logger, cfg *config) func(*incusapi.Project) bool {
	if len(cfg.Projects) > 0 {
		return func(p *incusapi.Project) bool {
			serve := slices.Contains(cfg.Projects, p.Name)
			if !serve {
				logger.Debug("Not watching project", "project", p.Name)
			} else {
				logger.Log(context.Background(), shared.LevelTrace, "Watching project", "project", p.Name)
			}
			return serve
		}
	}

	if cfg.ProjectMarker == "" {
		// Every project the certificate can see, which is the only answer that
		// works on a plain Incus.
		return nil
	}

	return func(p *incusapi.Project) bool {
		val := p.Config[cfg.ProjectMarker]
		serve := val == cfg.ProjectMarkerValue || slices.Contains(strings.Split(cfg.ProjectMarkerValue, ","), val)
		if !serve {
			logger.Debug("Not watching project", "project", p.Name)
		} else {
			logger.Log(context.Background(), shared.LevelTrace, "Watching project", "project", p.Name)
		}
		return serve
	}
}

// instanceServes decides which instances this daemon watches: watching is
// opt-in, so only instances with user.healthcheck.enabled set to true are
// served.
func instanceServes(logger *slog.Logger) func(*incusapi.Instance) bool {
	return func(i *incusapi.Instance) bool {
		if i == nil {
			return false
		}

		enabled := incusutil.IsTrue(i.Config[shared.HealthEnabledKey]) ||
			incusutil.IsTrue(i.ExpandedConfig[shared.HealthEnabledKey])
		if !enabled {
			logger.Log(context.Background(), shared.LevelTrace, "Not watching instance, healthcheck not enabled", "instance", i.Name)

			return false
		}

		return true
	}
}

// serveable is the same decision per event, for the checker: the list checks
// the event's project, the marker checks what the enricher read onto it.
func serveable(cfg *config) func(*iutil.Event) bool {
	if len(cfg.Projects) > 0 {
		return func(ev *iutil.Event) bool {
			return slices.Contains(cfg.Projects, ev.ProjectName())
		}
	}

	if cfg.ProjectMarker == "" {
		return nil
	}

	return func(ev *iutil.Event) bool {
		if !ev.Enriched(iutil.EnrichedProject) {
			return false
		}

		value, ok := ev.Project().ConfigValue(cfg.ProjectMarker)
		return ok && (value == cfg.ProjectMarkerValue || slices.Contains(strings.Split(cfg.ProjectMarkerValue, ","), value))
	}
}
