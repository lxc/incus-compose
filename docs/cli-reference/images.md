# Images

## build

Build the images of services with a `build:` block. Services without one are
skipped.

```
incus-compose build [SERVICE...]
```

| Option                | Description                                                                                                                                                           |
| --------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `--no-cache`          | Build without the builder's layer cache, and [bypass the shared image cache](../builds.md#image-caching)                                                              |
| `--pull`              | Pull policy for the images the build depends on: `always`, `missing` or `policy` (default), `never`. For fresh base images set `build.pull: true` in the compose file |
| `--builder`           | Preferred builder, a name or an absolute path                                                                                                                         |
| `-q`, `--quiet`       | No builder output, unless the build fails. _Since v1.6.0_                                                                                                             |
| `--build-arg`         | Set a build argument, `KEY=VALUE`, or `KEY` to take it from the environment (repeatable). Wins over `build.args`. _Since v1.6.0_                                      |
| `--with-dependencies` | Build the services they depend on too. _Since v1.6.0_                                                                                                                 |

`--memory`, `--provenance`, `--push`, `--sbom` and `--ssh` are ignored with a
warning. `--check` and `--print` warn too, and build nothing.

See [Builds](../builds.md) for the supported `build:` options.

_Since v1.0.0_

## pull

Pull the images of the services.

```
incus-compose pull [SERVICE...]
```

| Option                          | Description                              |
| ------------------------------- | ---------------------------------------- |
| `--policy`                      | `always` (default), `missing` or `never` |
| `--ignore-buildable`            | Skip images that can be built            |
| `--ignore-pull-failures`        | Pull what it can, ignore the rest        |
| `--include-deps`, `--with-deps` | Pull for linked services too             |
| `-q`, `--quiet`                 | No progress output. _Since v1.6.0_       |

`pull` also fetches the images of ic-healthd, ic-dns and the `run` helper. After
it, the server has everything for an [offline start](../air-gapped.md).

Running instances are left alone. The next `up`
[recreates](up-and-down.md#when-an-instance-is-recreated) those whose image
changed.

_Since v1.0.0_

## images

List the images the services use, as far as the server has them.

```
incus-compose images [SERVICE...]
```

| Option          | Description                                                          |
| --------------- | -------------------------------------------------------------------- |
| `--format`      | `table` (default), `compact` or `json`; `,noheader` drops the header |
| `-q`, `--quiet` | Only fingerprints                                                    |

For the images the compose file names, pulled or not, use
[`config --images`](inspect.md#config).

_Since v1.6.0_

## Environment variables

Every option can also be set with a variable, named
`INCUS_COMPOSE_<COMMAND>_<FLAG>`. Only `build --build-arg` is different, it
reads `INCUS_COMPOSE_BUILD_ARG`. See
[Environment Variables](../environment-variables.md#cli-configuration) for the
ones that several commands share.
