# Up and Down

## up

Create and start containers.

```
incus-compose up [SERVICE...]
```

| Option                  | Description                                                                                                                                                                                |
| ----------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `-d`, `--detach`        | Detached mode: run containers in the background                                                                                                                                            |
| `--recreate`            | Recreate containers even if they exist                                                                                                                                                     |
| `--force-recreate`      | Like `--recreate`, but leaves networks and sidecars alone                                                                                                                                  |
| `--no-recreate`         | Don't recreate existing containers, even if their config or image changed                                                                                                                  |
| `--no-start`            | Don't start containers after creating; implies `--detach`                                                                                                                                  |
| `--pull`                | Pull policy: `always` (refresh from the registry), `missing`/`policy` (use the store if present), `never` (never contact a registry; fail when the image is not stored); default: `policy` |
| `--build`               | Rebuild build-configured service images; skip upload and recreation when the fingerprint matches                                                                                           |
| `--no-build`            | Do not build images; fail if a required built image is missing                                                                                                                             |
| `--builder`             | Preferred builder, binary name or absolute path; empty for auto-detect                                                                                                                     |
| `--quiet-pull`          | Pull without printing progress information                                                                                                                                                 |
| `--quiet-build`         | Build without printing progress information                                                                                                                                                |
| `-w`, `--watch`         | Start the [watcher](watch.md) after the normal startup                                                                                                                                     |
| `--attach`              | Only stream the logs of the given services (repeatable)                                                                                                                                    |
| `--no-attach`           | Don't stream the logs of the given services (repeatable)                                                                                                                                   |
| `--no-deps`             | Don't start linked services (depends_on)                                                                                                                                                   |
| `--timeout`             | Stop/start timeout (default: 1m)                                                                                                                                                           |
| `--dependency-timeout`  | Max time to wait for `service_healthy` depends_on (default: 5m; `0` = no limit)                                                                                                            |
| `--scale`               | Scale service: `web=3` (repeatable)                                                                                                                                                        |
| `--no-dns`              | Don't start or configure DNS for the project                                                                                                                                               |
| `--dns-image`           | ic-dns image (default: `ghcr.io/lxc/incus-compose/ic-dns:latest`)                                                                                                                          |
| `--no-healthd`          | Don't create healthd sidecar for healthchecks                                                                                                                                              |
| `--external-healthd`    | Use an existing (unmanaged) healthd; don't create or look one up                                                                                                                           |
| `--healthd-image`       | Healthd OCI image; `{version}` is replaced with the incus-compose version                                                                                                                  |
| `--init`                | Image the `run` helper comes from, fetched here so a one-off works later; `{version}` is replaced with the incus-compose version                                                           |
| `--healthd-binary`      | Path to local ic-healthd binary (uses images:alpine/edge instead of OCI image)                                                                                                             |
| `--healthd-incus`       | Incus API URL healthd connects to; overrides `x-incus-compose.healthd.incus`; unset uses `core.https_address`, else the bridge IP                                                          |
| `--healthd-network`     | Network for healthd; overrides `x-incus-compose.healthd.network`; the bridge of the project it runs in if unset                                                                            |
| `--healthd-scope`       | `global` (shared daemon in the Incus `incus-compose` project, the default) or `project`; loses to a scope the project already carries                                                      |
| `--network-driver`      | Network driver to use for project networks: `auto` (default), `ovn`, or `bridge`                                                                                                           |
| `--network-uplink`      | Uplink network for OVN networks (e.g. `incusbr0`)                                                                                                                                          |
| `--allow-local-storage` | Allow multi-replica or global deployment on an Incus cluster without a remote/shared storage pool                                                                                          |

For docker compose compatibility `-y/--yes`, `-V/--renew-anon-volumes` and
`--wait` are accepted and change nothing. `--wait-timeout`,
`--abort-on-container-exit`, `--abort-on-container-failure`,
`--always-recreate-deps`, `--attach-dependencies`, `--exit-code-from` and
`--menu` print a warning and are ignored.

Without `--detach`, `up` streams logs from all started services (equivalent to
running `logs --follow` immediately after). Use `--detach` to return as soon as
containers are started. `--no-start` implies it: there is nothing to stream logs
from. `up --watch` instead starts the [watcher](watch.md) after startup; watch
does not attach service logs, and stops the services on interrupt. It cannot be
combined with `--detach` or `--no-build`; use [`watch`](watch.md) to leave the
services running.

For services with `build:`, `up` builds missing images by default. Use `--build`
to force a rebuild or `--no-build` to require the image to already exist.
`--build` compares the builder's OCI fingerprint, or an artifact hash for custom
builders, with the stored image. A matching fingerprint skips the upload and
leaves instances alone. An upload replaces the image and recreates the services
using it; every other service is left alone. `--recreate` is how you recreate
the whole project. See [Builds](../builds.md) for details.

`up` recreates on the same rule whenever the image a service names in the
project is no longer the one its instance was created from: the instance is torn
down and made again from the new one. What replaced the image does not matter -
`--pull always`, an earlier [`pull`](images.md#pull), or a build - so `pull`
followed by `up` rolls out a moved tag, as in Docker Compose. Only the project's
copy counts: a tag that moved on its registry recreates once `pull` or
`--pull always` fetches it. Naming a different image also changes the service
config, which recreates it as below.

`up` recreates the instances whose service config differs from what they were
created from. Every instance carries the hash of its service in the
`user.label.incus-compose.config-hash` label, and `config --hash` prints the
hash of the current file. The hash covers the service as written, `x-incus` and
`x-incus-compose` blocks included, but not `build`, `pull_policy`, `scale`,
`depends_on`, `profiles` or `deploy.replicas`, and not a new image behind an
unchanged tag (that recreates on the image rule above). Nothing outside the
service counts either: the top-level `x-incus-compose` block, the network,
volume, secret and config definitions, and the contents of secret and config
files. The service is hashed after interpolation, with the project directory
stripped from resolved paths, so moving the project directory does not mark
instances changed; changing a variable the file interpolates still does.
`config --hash '*'` (quoted, or the shell expands it) prints every service.
Instances created before this version have no label and are never treated as
changed. `ps` marks drifted instances `(config changed)`.

_Since: v1.3.0_

_Changed in v1.5.2_: Configs and secrets calculate with the hash and paths don't
matter anymore

### Image override

An instance can run an image other than its service's, for example after an
updater, a script or a person ran `incus rebuild` on it. Whoever moves it sets
two keys, and `up` leaves it on its image:

| Key                                    | Value                                                                        |
| -------------------------------------- | ---------------------------------------------------------------------------- |
| `user.incus-compose.image-override`    | The image the instance runs instead of its service's                         |
| `user.incus-compose.image-override-of` | The service image it replaces, as the instance's `user.image_alias` holds it |

```
incus rebuild <fingerprint of the new image> web-1 --project <project>
incus config set web-1 --project <project> \
  user.incus-compose.image-override=docker.io/library/busybox:1.37-glibc \
  user.incus-compose.image-override-of=<user.image_alias of web-1>
```

The override is in force while both keys are set and `image-override-of` matches
the image the compose file names. It is then never a reason to recreate the
instance, not with `--pull always` and not after a `pull`. `--recreate`, and the
recreate of a service whose image `--build` rebuilt, take the instance down
first: it comes back from the compose file's image, without the two keys. Once
the compose file names another image, the override no longer applies, and the
change of service config recreates the instance from the file's image without
the two keys.

A change to the rest of the service config recreates the instance on the
override, keeping both keys. An override image missing from the project is
fetched as `--pull` allows. If it cannot be had, `up` fails before it stops the
instance, which keeps running on the override; a rolling update with
`failure_action: continue` skips the batch instead. `incus config unset` on the
two keys hands the instance back to the compose file; the next `up` recreates
it.

incus-compose does not write the two keys.

## create

Create containers without starting them, as `up --no-start` does. It takes the
flags of `up` that do not concern starting or attaching.

```
incus-compose create [SERVICE...]
```

## scale

Set the number of replicas of one or more services, creating and starting or
removing instances to match.

```
incus-compose scale SERVICE=REPLICAS...
```

| Option                  | Description                                                                                       |
| ----------------------- | ------------------------------------------------------------------------------------------------- |
| `--no-deps`             | Don't start linked services (depends_on)                                                          |
| `--timeout`             | Stop/start timeout (default: 2m)                                                                  |
| `--dependency-timeout`  | Max time to wait for `service_healthy` depends_on (default: 5m; `0` = no limit)                   |
| `--no-healthd`          | Don't create healthd sidecar for healthchecks                                                     |
| `--external-healthd`    | Use an existing (unmanaged) healthd; don't create or look one up                                  |
| `--no-dns`              | Don't start or configure DNS for the project                                                      |
| `--allow-local-storage` | Allow multi-replica or global deployment on an Incus cluster without a remote/shared storage pool |

```bash
incus-compose scale web=3 worker=2
```

It is `up --detach --scale web=3 --scale worker=2 web worker`, so it also
recreates outdated instances of those services, and brings linked services to
the count in the compose file. Use `--no-deps` to leave linked services as they
are. The count is not persisted: the next plain `up` goes back to the compose
file's.

## down

Stop and remove containers. Volumes and the image cache are kept. `--images` (or
`--rmi`) also removes the per-project image copies - including the image each
removed instance ran, which an old tag can leave behind. Use `--volumes` to also
delete volumes while keeping the project, or `--project` to remove everything
(project and volumes).

```
incus-compose down [SERVICE...]
```

| Option               | Description                                                                                           |
| -------------------- | ----------------------------------------------------------------------------------------------------- |
| `--project`          | Remove the project (and its volumes)                                                                  |
| `--volumes`          | Also delete volumes, but keep the project                                                             |
| `--rmi`              | Remove service images, including ones removed instances ran: `local` or `all` (docker compose compat) |
| `--images`           | Remove known project images, including ones removed instances ran (`--rmi local`)                     |
| `--timeout`          | Stop timeout (default: 10s)                                                                           |
| `--no-deps`          | Don't stop linked services (depends_on)                                                               |
| `--no-networks`      | Don't touch networks                                                                                  |
| `--external-healthd` | Use an existing (unmanaged) healthd; don't look one up                                                |
| `--no-healthd`       | Don't stop/remove healthd sidecar                                                                     |
| `--no-dns`           | Don't stop/remove dns sidecar (project-scoped)                                                        |

An instance takes its own volumes down with it, so `--volumes` reaches the ones
[an image declared](../compose-compatibility/volumes.md#image-volumes) as well.
After a plain `down` the instance is gone and there is nothing left to ask:
those volumes stay until `--project`, or until the next `up` recreates the
instance that owns them.

_Changed in 1.0.0-rc.1_: `--volumes` is now no more an alias for `--project` but
deletes volumes.

## Environment variables

Flags given on the command line win. See
[Environment Variables](../environment-variables.md) for the resolution order
and the flags that deliberately have none.

| Command   | Variable                                 | Flag                    | Description                                                     |
| --------- | ---------------------------------------- | ----------------------- | --------------------------------------------------------------- |
| `up`      | `INCUS_COMPOSE_UP_NO_START`              | `--no-start`            | Don't start containers after creating                           |
| `up`      | `INCUS_COMPOSE_UP_TIMEOUT`               | `--timeout`             | Timeout for stopping/starting a service                         |
| `up`      | `INCUS_COMPOSE_UP_DEPENDENCY_TIMEOUT`    | `--dependency-timeout`  | Max wait for `service_healthy` depends_on                       |
| `up/down` | `INCUS_COMPOSE_SCALE`                    | `--scale`               | Scale SERVICE to NUM instances                                  |
| `up`      | `INCUS_COMPOSE_UP_PULL`                  | `--pull`                | Pull policy                                                     |
| `up`      | `INCUS_COMPOSE_UP_BUILD`                 | `--build`               | Build images before starting                                    |
| `up`      | `INCUS_COMPOSE_UP_BUILDER`               | `--builder`             | Preferred builder binary or path                                |
| `up`      | `INCUS_COMPOSE_UP_QUIET_PULL`            | `--quiet-pull`          | Pull without progress output                                    |
| `up`      | `INCUS_COMPOSE_UP_QUIET_BUILD`           | `--quiet-build`         | Build without progress output                                   |
| `up`      | `INCUS_COMPOSE_UP_WATCH`                 | `--watch`, `-w`         | Watch for file changes after startup                            |
| `up`      | `INCUS_COMPOSE_UP_NO_RECREATE`           | `--no-recreate`         | Don't recreate existing containers                              |
| `up`      | `INCUS_COMPOSE_UP_ATTACH`                | `--attach`              | Only stream these services' logs                                |
| `up`      | `INCUS_COMPOSE_UP_NO_ATTACH`             | `--no-attach`           | Don't stream these services' logs                               |
| `up`      | `INCUS_COMPOSE_UP_NO_BUILD`              | `--no-build`            | Do not build images even if missing                             |
| `up`      | `INCUS_COMPOSE_UP_NO_DEPS`               | `--no-deps`             | Don't start linked services                                     |
| `up`      | `INCUS_COMPOSE_UP_DETACH`                | `--detach`, `-d`        | Run containers in the background                                |
| `up/down` | `INCUS_COMPOSE_NO_HEALTHD`               | `--no-healthd`          | Don't create the healthd sidecar                                |
| `up/down` | `INCUS_COMPOSE_NO_DNS`                   | `--no-dns`              | Don't start/configure or remove DNS                             |
| `up`      | `INCUS_COMPOSE_DNS_IMAGE`                | `--dns-image`           | ic-dns image                                                    |
| `up`      | `INCUS_COMPOSE_EXTERNAL_HEALTHD`         | `--external-healthd`    | Use healthd but don't create/look it up                         |
| `up`      | `INCUS_COMPOSE_HEALTHD_IMAGE`            | `--healthd-image`       | Healthd OCI image                                               |
| `up`      | `INCUS_COMPOSE_HEALTHD_BINARY`           | `--healthd-binary`      | Local ic-healthd binary path                                    |
| `up`      | `INCUS_COMPOSE_HEALTHD_INCUS`            | `--healthd-incus`       | Incus API URL for the sidecar                                   |
| `up`      | `INCUS_COMPOSE_HEALTHD_NETWORK`          | `--healthd-network`     | Network for the sidecar                                         |
| `up`      | `INCUS_COMPOSE_HEALTHD_SCOPE`            | `--healthd-scope`       | `global` or `project`                                           |
| `up`      | `INCUS_COMPOSE_NETWORK_DRIVER`           | `--network-driver`      | Network driver (`auto`, `ovn`, `bridge`)                        |
| `up`      | `INCUS_COMPOSE_NETWORK_UPLINK`           | `--network-uplink`      | Uplink network for OVN networks                                 |
| `up`      | `INCUS_COMPOSE_ALLOW_LOCAL_STORAGE`      | `--allow-local-storage` | Allow multi-replica or global deployment without shared storage |
| `scale`   | `INCUS_COMPOSE_SCALE_NO_DEPS`            | `--no-deps`             | Don't start linked services                                     |
| `scale`   | `INCUS_COMPOSE_SCALE_TIMEOUT`            | `--timeout`             | Timeout for stopping/starting a service                         |
| `scale`   | `INCUS_COMPOSE_SCALE_DEPENDENCY_TIMEOUT` | `--dependency-timeout`  | Max wait for `service_healthy` depends_on                       |
| `down`    | `INCUS_COMPOSE_DOWN_RMI`                 | `--rmi`                 | Remove images used by services                                  |
| `down`    | `INCUS_COMPOSE_DOWN_IMAGES`              | `--images`              | Remove known images from the project                            |
| `down`    | `INCUS_COMPOSE_DOWN_TIMEOUT`             | `--timeout`             | Timeout for stopping                                            |
| `down`    | `INCUS_COMPOSE_DOWN_NO_DEPS`             | `--no-deps`             | Don't stop linked services                                      |
| `down`    | `INCUS_COMPOSE_EXTERNAL_HEALTHD`         | `--external-healthd`    | Use healthd but don't look it up                                |
| `down`    | `INCUS_COMPOSE_DOWN_NO_NETWORKS`         | `--no-networks`         | Don't touch networks                                            |

`scale` also reads the `INCUS_COMPOSE_NO_HEALTHD`, `INCUS_COMPOSE_NO_DNS`,
`INCUS_COMPOSE_EXTERNAL_HEALTHD` and `INCUS_COMPOSE_ALLOW_LOCAL_STORAGE` of
`up`.

`up --recreate`, `up --force-recreate` and `down --project`/`--volumes` have no
variable - see the exceptions table in
[Environment Variables](../environment-variables.md#cli-configuration).
