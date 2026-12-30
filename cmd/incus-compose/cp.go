package main

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os/exec"
	"slices"
	"strconv"
	"strings"

	"github.com/lxc/incus/v7/shared/util"
	"github.com/urfave/cli/v3"

	"github.com/lxc/incus-compose/client"
	"github.com/lxc/incus-compose/project"
)

// copyPath is one side of a cp argument: a path inside a service's instance
// when service is set, a local path otherwise.
type copyPath struct {
	service string
	path    string
}

// splitCopyPath reads "SERVICE:PATH" when the part before the colon names a
// compose service. Everything else is local, which is what keeps "-", a
// Windows drive and a relative path holding a colon out of the service side.
func splitCopyPath(arg string, services []string) copyPath {
	name, path, ok := strings.Cut(arg, ":")
	if !ok || !slices.Contains(services, name) {
		return copyPath{path: arg}
	}

	return copyPath{service: name, path: path}
}

// instancePath renders the instance-relative half as incus spells it,
// "<instance>/<path>", which resolves from the instance's root.
func instancePath(instance string, path string) string {
	return instance + "/" + strings.TrimPrefix(path, "/")
}

// allServiceInstances returns every existing instance of a service, the ones
// `run` created last.
func allServiceInstances(ctx context.Context, c *client.Client, service string) ([]*client.Instance, error) {
	conn, err := c.Connection()
	if err != nil {
		return nil, err
	}

	existing, err := conn.GetInstances(ctx, c.IncusProject(), nil)
	if err != nil {
		return nil, err
	}

	replicas, oneOffs := []*client.Instance{}, []*client.Instance{}
	for _, e := range existing {
		if e.Config[project.ServiceLabelKey] != service || util.IsTrue(e.Config[client.TempInstanceKey]) {
			continue
		}

		r, err := c.Resource(client.KindInstance, e.Name, &client.InstanceConfig{})
		if err != nil {
			return nil, err
		}

		inst, ok := r.(*client.Instance)
		if !ok {
			continue
		}

		err = client.RunAction(ctx, inst, client.ActionEnsure)
		if err != nil {
			return nil, err
		}

		if util.IsTrue(e.Config[project.OneOffKey]) {
			oneOffs = append(oneOffs, inst)
		} else {
			replicas = append(replicas, inst)
		}
	}

	if len(replicas)+len(oneOffs) == 0 {
		return nil, client.ErrNotFound.WithText("service instance not found")
	}

	return append(replicas, oneOffs...), nil
}

// newCpCommand implements `incus-compose cp` similar to `docker compose cp`.
func newCpCommand(g *globalFlags) *cli.Command {
	var index int
	var archive bool
	var followLink bool
	var all bool

	return &cli.Command{
		Name:          "cp",
		Usage:         "Copy files between a service's instance and the local filesystem",
		Category:      "compose",
		ArgsUsage:     "SERVICE:SRC_PATH DEST_PATH|- | SRC_PATH|- SERVICE:DEST_PATH",
		ShellComplete: completeServicePath(g),
		Flags: []cli.Flag{
			&cli.IntFlag{
				Name:        "index",
				Usage:       "Index of the container if service has multiple replicas",
				Value:       0,
				Destination: &index,
				Sources:     cli.EnvVars("INCUS_COMPOSE_CP_INDEX"),
			},
			&cli.BoolFlag{
				Name:        "all",
				Usage:       "Copy to all instances of the service, including those created by the run command; --index wins",
				Destination: &all,
				Sources:     cli.EnvVars("INCUS_COMPOSE_CP_ALL"),
			},
			&cli.BoolFlag{
				Name:        "archive",
				Aliases:     []string{"a"},
				Usage:       "Archive mode: keep the source's uid/gid instead of the instance's",
				Destination: &archive,
				Sources:     cli.EnvVars("INCUS_COMPOSE_CP_ARCHIVE"),
			},
			&cli.BoolFlag{
				Name:        "follow-link",
				Aliases:     []string{"L"},
				Usage:       "Always follow symbolic links in SRC_PATH",
				Destination: &followLink,
				Sources:     cli.EnvVars("INCUS_COMPOSE_CP_FOLLOW_LINK"),
			},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			args := cmd.Args().Slice()
			if len(args) != 2 {
				return fmt.Errorf("usage: %s SERVICE:SRC_PATH DEST_PATH | %s SRC_PATH SERVICE:DEST_PATH", cmd.Name, cmd.Name)
			}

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

			services := slices.Sorted(maps.Keys(p.Services))
			src := splitCopyPath(args[0], services)
			dst := splitCopyPath(args[1], services)

			switch {
			case src.service != "" && dst.service != "":
				c.LogError("Copying between services is not supported", "source", src.service, "destination", dst.service)
				return errLogged.Wrap(fmt.Errorf("copying between services is not supported"))
			case src.service == "" && dst.service == "":
				c.LogError("Neither path names a service", "source", args[0], "destination", args[1],
					"services", strings.Join(services, ", "))
				return errLogged.Wrap(fmt.Errorf("one path must be SERVICE:PATH"))
			}

			service := src.service
			if service == "" {
				service = dst.service
			}

			var instances []*client.Instance
			if all && !cmd.IsSet("index") {
				instances, err = allServiceInstances(ctx, c, service)
				if err != nil {
					c.LogError("Getting the service's instances", "service", service, "error", err)
					return errLogged.Wrap(err)
				}

				// As in docker compose, a pull reads from one instance only.
				if src.service != "" {
					instances = instances[:1]
				}
			} else {
				inst, err := serviceInstance(ctx, c, p, service, index)
				if err != nil {
					return err
				}
				instances = []*client.Instance{inst}
			}

			if src.path == "-" && len(instances) > 1 {
				c.LogError("Standard input can only be copied to one instance", "instances", len(instances))
				return errLogged.Wrap(errors.New("standard input can only be copied to one instance"))
			}

			var errs error
			for _, inst := range instances {
				// Recursive throughout: a directory needs it, a plain file does
				// not mind, and it is what leaves a symlink a symlink as docker does.
				iArgs := []string{"file", "", "--recursive"}
				if followLink {
					iArgs = append(iArgs, "--dereference")
				}

				if src.service != "" {
					iArgs[1] = "pull"
					iArgs = append(iArgs, instancePath(inst.IncusName(), src.path), dst.path)
				} else {
					iArgs[1] = "push"

					// As with configs and secrets, a file lands owned by the
					// instance's user rather than root; --archive keeps the source's.
					if !archive {
						iArgs = append(iArgs,
							"--uid", strconv.FormatUint(inst.State().UID, 10),
							"--gid", strconv.FormatUint(inst.State().GID, 10))
					}

					iArgs = append(iArgs, src.path, instancePath(inst.IncusName(), dst.path))
				}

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

				// One instance failing does not keep the file from the others.
				err = runIncus(ctx, cmd.Root().Writer, cmd.Root().ErrWriter, proxyRemote(g.Remote), []string{"INCUS_PROJECT=" + c.IncusProject()}, iArgs...)
				errs = errors.Join(errs, err)
			}

			return errs
		},
	}
}
