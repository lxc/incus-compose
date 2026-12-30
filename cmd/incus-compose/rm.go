package main

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strings"

	"github.com/lxc/incus/v7/shared/util"
	"github.com/urfave/cli/v3"

	"github.com/lxc/incus-compose/client"
	"github.com/lxc/incus-compose/iclient"
	"github.com/lxc/incus-compose/project"
	"github.com/lxc/incus-compose/shared"
)

// newRmCommand implements `incus-compose rm` as a passthrough to incus delete:
// it resolves the selected services' instances and shells out, so incus does
// the deletion and, unless --force, the confirmation prompt docker compose rm
// asks for. One-offs are never removed, as in docker compose rm.
func newRmCommand(g *globalFlags) *cli.Command {
	var force bool
	var stop bool
	var volumes bool
	var services []string

	return &cli.Command{
		Name:      "rm",
		Usage:     "Remove stopped service instances",
		Category:  "compose",
		ArgsUsage: "[SERVICE...]",
		Arguments: []cli.Argument{
			&cli.StringArgs{Name: "service", Max: -1, Destination: &services},
		},
		ShellComplete: completeService(g),
		Flags: []cli.Flag{
			&cli.BoolFlag{
				Name:        "force",
				Aliases:     []string{"f"},
				Usage:       "Don't ask to confirm removal",
				Destination: &force,
				Sources:     cli.EnvVars("INCUS_COMPOSE_RM_FORCE"),
			},
			&cli.BoolFlag{
				Name:        "stop",
				Aliases:     []string{"s"},
				Usage:       "Stop the instances, if required, before removing",
				Destination: &stop,
				Sources:     cli.EnvVars("INCUS_COMPOSE_RM_STOP"),
			},
			&cli.BoolFlag{
				Name:        "volumes",
				Aliases:     []string{"v"},
				Usage:       "Remove anonymous volumes attached to instances (accepted but not implemented)",
				Destination: &volumes,
				Sources:     cli.EnvVars("INCUS_COMPOSE_RM_VOLUMES"),
			},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			if volumes {
				_, _ = fmt.Fprintf(cmd.Root().ErrWriter, "Warning: --volumes is not supported and will be ignored\n")
			}

			p, c, err := loadProject(ctx, g)
			if err != nil {
				return err
			}
			defer func() { _ = c.Done() }()

			err = checkServices(p, c, services)
			if err != nil {
				return err
			}

			running, stopped, err := rmInstances(ctx, c, p, services)
			if err != nil {
				return err
			}

			targets := stopped
			if stop {
				targets = append(slices.Clone(stopped), running...)
			} else if len(running) > 0 {
				c.LogWarn("Skipping running instances, pass --stop to remove them", "instances", running)
			}
			slices.Sort(targets)

			if len(targets) == 0 {
				return nil
			}

			var cmds [][]string
			if stop && len(running) > 0 {
				slices.Sort(running)
				cmds = append(cmds, append([]string{"stop"}, running...))
			}

			del := []string{"delete"}
			if !force {
				del = append(del, "--interactive")
			}
			cmds = append(cmds, append(del, targets...))

			for _, iArgs := range cmds {
				if g.DryRun {
					execPath, err := exec.LookPath("incus")
					if err != nil {
						return errors.New("'incus' not found in PATH")
					}

					_, err = fmt.Fprintf(cmd.Root().Writer, "%s %s\n", execPath, strings.Join(iArgs, " "))
					if err != nil {
						return err
					}
					continue
				}

				err = runIncus(ctx, cmd.Root().Writer, cmd.Root().ErrWriter, proxyRemote(g.Remote), []string{"INCUS_PROJECT=" + c.IncusProject()}, iArgs...)
				if err != nil {
					return err
				}
			}
			return nil
		},
	}
}

// rmInstances splits the project's managed instances of the selected services
// (all when empty) into running and removable ones. One-offs, sidecars and
// temporary instances are never targets, as in docker compose rm.
func rmInstances(ctx context.Context, c *client.Client, p *project.Project, services []string) (running, stopped []string, err error) {
	conn, err := c.Connection()
	if err != nil {
		return nil, nil, err
	}

	instances, err := conn.GetInstances(ctx, c.IncusProject(), &iclient.GetInstancesArgs{Full: true})
	if err != nil {
		return nil, nil, err
	}

	selected := map[string]bool{}
	for _, s := range services {
		selected[s] = true
	}

	for _, inst := range instances {
		if !util.IsTrue(inst.Config[managedKey]) {
			continue
		}
		if util.IsTrue(inst.Config[project.OneOffKey]) ||
			util.IsTrue(inst.Config[client.HealthKeyPrefix+"daemon"]) ||
			inst.Config[shared.DNSDaemonScopeKey] != "" ||
			util.IsTrue(inst.Config[client.TempInstanceKey]) {
			continue
		}

		service := inst.Config[project.ServiceLabelKey]
		if len(selected) > 0 && !selected[service] {
			continue
		}
		if len(selected) == 0 {
			if _, ok := p.Services[service]; !ok {
				continue
			}
		}

		status := ""
		if inst.State != nil {
			status = inst.State.Status
		}
		if status == "Running" {
			running = append(running, inst.Name)
		} else {
			stopped = append(stopped, inst.Name)
		}
	}
	return running, stopped, nil
}
