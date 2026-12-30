# Watch

`watch` applies `develop.watch` rules to running services. Use it on its own, or
start the services and the watcher together with `up --watch`:

```bash
incus-compose watch [SERVICE...]
incus-compose up --watch [SERVICE...]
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

Standalone `watch` builds and starts the selected services first. Like docker
compose, it rebuilds every service that has both `build` and `develop`, even
when an image exists; `up --watch` only builds what is missing, unless `--build`
is given. `--no-up` skips that startup and expects the project and instances to
exist already. `up --watch` starts the watcher after its normal startup. Watch
reports its own actions but does not attach service logs; use
`incus-compose logs -f` separately. Files edited while the services start are
applied right after. An error is logged and ends the batch for that service
only; a failed restart for a changed config, secret or seeded file is retried on
the next batch. `up --watch` stops services on interrupt, like `up`; standalone
`watch` leaves them running.

## Options

| Option                 | Environment variables                    | Description                                              |
| ---------------------- | ---------------------------------------- | -------------------------------------------------------- |
| `--no-up`              | `INCUS_COMPOSE_WATCH_NO_UP`              | Do not build and start services before watching          |
| `--quiet`, `-q`        | `INCUS_COMPOSE_WATCH_QUIET`              | Suppress build output                                    |
| `--timeout`            | `INCUS_COMPOSE_WATCH_TIMEOUT`            | Stop/start timeout (default: 2m)                         |
| `--dependency-timeout` | `INCUS_COMPOSE_WATCH_DEPENDENCY_TIMEOUT` | Healthy-dependency timeout (default: 5m; `0` = no limit) |
| `--scale`              | `INCUS_COMPOSE_SCALE`                    | Scale service: `web=3` (repeatable)                      |
| `--pull`               | `INCUS_COMPOSE_WATCH_PULL`               | Pull policy: `always`, `missing`/`policy`, or `never`    |
| `--builder`            | `INCUS_COMPOSE_WATCH_BUILDER`            | Preferred builder binary or absolute path                |

`up` also accepts `--watch/-w` and `--quiet-build`; see
[up and down](up-and-down.md).

## Actions

| Action         | Behavior                                                                                                                |
| -------------- | ----------------------------------------------------------------------------------------------------------------------- |
| `sync`         | Copy changed files to `target`, including recursive deletion of removed paths, but never of a `target` directory itself |
| `sync+restart` | Sync, then restart every replica of the service                                                                         |
| `sync+exec`    | Sync, then run the configured service hook in every replica                                                             |
| `restart`      | Restart every replica of the service                                                                                    |
| `rebuild`      | Force-build the service image and recreate every replica, even if content matches; replaces a restart in the same batch |

`path` is resolved from the project directory. `include` and `ignore` use
`.dockerignore` patterns; the build's `.dockerignore`, `.git` directories and
common editor temporary files are excluded too. `initial_sync` copies the
matching files before events are processed; it does not delete files or restart
the service, and it leaves out compose files and Dockerfiles. Events are
deduplicated in a 500 ms sliding batch. A service with `build` but without rules
is not watched. The dependencies of a selected service are watched with it.

## Configs, secrets and seeded files

incus-compose also watches files it copies itself:

- File-backed `configs` and `secrets`, and single-file `x-incus-compose.seed`
  mounts, restart every consuming replica and then update its config hash. A
  service that already differed from the compose file when the watcher started
  keeps its old hash, so the next `up` still recreates it.
- Directory seed mounts run `Ensure` then `Start` on each changed storage
  volume, reseeding it without restarting the consumer. Volume `Ensure`, image
  `Ensure`, and volume `Start` run sequentially with a 500 ms backoff before
  every call so bursts do not hammer `Ensure`.
- A shared source updates all of its consumers. Pass-through bind mounts are
  already live and are not copied.
- With `x-incus-compose.seed`, files deleted from the source directory stay in
  the volume. With [`sync`](../extras.md#volume-sync) they are deleted there
  too, like anything else that is not in the source.

Docker's `--prune` is intentionally not provided: incus-compose's shared image
cache and image ownership rules are not Docker's dangling-project-image model.
