# Images

## build

Build or rebuild service images for services that define `build:`.

```
incus-compose build [SERVICE...]
```

| Option                | Description                                                                                                                                                                                     |
| --------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `--no-cache`          | Disable the builder's layer cache, and skip the shared image cache the build would otherwise land in (see [Builds - Image Caching](../builds.md#image-caching))                                 |
| `--pull`              | Pull policy for the images this build depends on: `always`, `missing`/`policy`, `never`. Base-image freshness is the builder's own concern, set `build.pull: true` in the compose file for that |
| `--build-arg`         | Build-time variable `KEY=VALUE`, or `KEY` to take it from the environment (repeatable); wins over `build.args`                                                                                  |
| `--with-dependencies` | Also build the services the given ones depend on                                                                                                                                                |

`--memory`, `--provenance`, `--push`, `--sbom` and `--ssh` print a warning and
are ignored. `--check` and `--print` print a warning and build nothing.

When service names are provided, only matching build-configured services are
built. Services without `build:` are skipped. Built images are imported into the
Incus project and used by `up`.

See [Builds](../builds.md): for supported Compose build options and
requirements.

## pull

Pull service images.

```
incus-compose pull [SERVICE...]
```

| Option                          | Description                                                                    |
| ------------------------------- | ------------------------------------------------------------------------------ |
| `--ignore-buildable`            | Ignore images that can be built                                                |
| `--ignore-build-failures`       | Pull what it can and ignores images with pull failures                         |
| `--policy`                      | Pull policy: `always` (default), `missing`, `never`                            |
| `--no-healthd`                  | Don't pull the healthd sidecar                                                 |
| `--healthd-image`               | Healthd OCI image to use; {version} is replaced with the incus-compose version |
| `--init`                        | Image the `run` helper comes from; {version} is replaced likewise              |
| `--include-deps`, `--with-deps` | Also pull linked services                                                      |

`pull` is the only command that needs a registry, and it fetches the ic-healthd
and `run` helper images alongside the service images. That is what an
[air-gapped or proxied install](../air-gapped.md) is built on.

`pull` leaves running instances alone; see [up](up-and-down.md#up) for when the
next `up` recreates them.

## Environment variables

Flags given on the command line win. See
[Environment Variables](../environment-variables.md) for the resolution order
and the flags that deliberately have none.

| Command | Variable                                  | Flag                     | Description                       |
| ------- | ----------------------------------------- | ------------------------ | --------------------------------- |
| `build` | `INCUS_COMPOSE_BUILD_NO_CACHE`            | `--no-cache`             | Do not use a cache when building  |
| `build` | `INCUS_COMPOSE_BUILD_PULL`                | `--pull`                 | Pull policy                       |
| `build` | `INCUS_COMPOSE_BUILD_BUILDER`             | `--builder`              | Preferred builder binary or path  |
| `build` | `INCUS_COMPOSE_BUILD_ARG`                 | `--build-arg`            | Build-time variables              |
| `build` | `INCUS_COMPOSE_BUILD_WITH_DEPENDENCIES`   | `--with-dependencies`    | Also build dependencies           |
| `pull`  | `INCUS_COMPOSE_PULL_IGNORE_BUILDABLE`     | `--ignore-buildable`     | Ignore images that can be built   |
| `pull`  | `INCUS_COMPOSE_PULL_IGNORE_PULL_FAILURES` | `--ignore-pull-failures` | Pull what it can, ignore failures |
| `pull`  | `INCUS_COMPOSE_PULL_INCLUDE_DEPS`         | `--include-deps`         | Also pull linked services         |
| `pull`  | `INCUS_COMPOSE_PULL_POLICY`               | `--policy`               | Pull policy                       |
| `pull`  | `INCUS_COMPOSE_NO_HEALTHD`                | `--no-healthd`           | Don't pull the healthd sidecar    |
| `pull`  | `INCUS_COMPOSE_HEALTHD_IMAGE`             | `--healthd-image`        | Healthd OCI image                 |
