# Watch

`watch` applies the `develop.watch` rules of your services: when a file changes,
it is copied into the running instance, or the instance is restarted or rebuilt.

```bash
incus-compose watch [SERVICE...]         # leaves the services running when you stop it
incus-compose up --watch [SERVICE...]    # stops them, like up
```

```yaml
services:
  web:
    build: .
    develop:
      watch:
        - path: ./www
          action: sync
          target: /www
          initial_sync: true
          ignore:
            - node_modules/
        - path: ./hook
          action: sync+exec
          target: /hook
          exec:
            command: ["sh", "-c", "cat /hook/message > /tmp/reloaded"]
        - path: ./package.json
          action: rebuild
```

Both start the services first. `watch` builds every service that has `build` and
`develop`, also when an image exists. `up --watch` builds only what is missing,
or everything with `--build`. `watch --no-up` expects the services to run
already.

You see what the watcher does, but not the logs of the services. For those run
`incus-compose logs -f` next to it.

_Since v1.6.0_

## Options

| Option                 | Description                                                                                 |
| ---------------------- | ------------------------------------------------------------------------------------------- |
| `--no-up`              | Do not build and start the services first                                                   |
| `-q`, `--quiet`        | No build output                                                                             |
| `--timeout`            | Timeout for stopping and starting a service (default: 2m)                                   |
| `--dependency-timeout` | How long to wait for `depends_on` conditions (default: 5m, `0` waits forever)               |
| `--scale`              | Number of instances, `web=3` (repeatable)                                                   |
| `--pull`               | Pull policy: `always`, `missing`, `never` or `policy` (default), see [`up`](up-and-down.md) |
| `--builder`            | Preferred builder, a name or an absolute path                                               |

The options of `up --watch` are those of [`up`](up-and-down.md#up).

## Actions

| Action         | What happens                                                                |
| -------------- | --------------------------------------------------------------------------- |
| `sync`         | Changed files are copied to `target`, deleted ones are deleted there        |
| `sync+restart` | The same, then the service restarts                                         |
| `sync+exec`    | The same, then the command in `exec` runs in the service                    |
| `restart`      | The service restarts                                                        |
| `rebuild`      | The image is built and the service recreated, even if the image is the same |

Every action applies to all replicas of the service.

- `path` is relative to the project directory.
- `include` and `ignore` take `.dockerignore` patterns. The `.dockerignore` of
  the build, `.git` directories and temporary files of editors are always
  ignored.
- `initial_sync` copies all matching files at the start. It deletes nothing,
  does not restart the service, and leaves out compose files and Dockerfiles.
- Changes are collected for half a second and applied together.
- The services a named service depends on are watched too. A service with
  `build` but without rules is not.
- An error is logged and ends the batch for that service. The others go on.

## Configs, secrets and seeded files

Files that incus-compose copies into instances are watched as well, without any
rule:

| Changed file                                                   | What happens                                                                                   |
| -------------------------------------------------------------- | ---------------------------------------------------------------------------------------------- |
| a file of `configs` or `secrets`                               | The services that use it restart                                                               |
| a single file mounted with `x-incus-compose.seed`              | The services that use it restart                                                               |
| a directory mounted with [`seed`](../extras.md#volume-seeding) | Changed files are copied to the volume, without a restart. Files you delete stay in the volume |
| a directory mounted with [`sync`](../extras.md#volume-sync)    | The same, but files you delete are deleted in the volume too                                   |

A failed restart is tried again with the next change. Ordinary bind mounts need
no watching, since the service sees the files directly.

## Environment variables

Every option can also be set with a variable, named
`INCUS_COMPOSE_<COMMAND>_<FLAG>`. See
[Environment Variables](../environment-variables.md#cli-configuration) for the
ones that several commands share.
