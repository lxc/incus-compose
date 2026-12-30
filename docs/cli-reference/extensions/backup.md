# Backup

Copy the project's named volumes into a separate Incus project,
`<project>-backup`, and keep per-run restore points on them. `down`,
`down --volumes` and `down --project` never touch that project, which is the
point of it.

Demo: https://asciinema.org/a/1263992

```
incus-compose backup <subcommand>
```

| Subcommand            | Description                                      |
| --------------------- | ------------------------------------------------ |
| `create [SERVICE...]` | Copy the volumes and take a restore point        |
| `export [SERVICE...]` | Write a run, and the images, to a directory      |
| `list`                | The runs recorded so far                         |
| `verify [TIMESTAMP]`  | Check a run's restore points are all still there |
| `restore [TIMESTAMP   | NAME] [SERVICE...]`                              | Put a run's contents back into the project's volumes |
| `delete [TIMESTAMP]`  | Drop a run, or prune with `--keep-last`          |

Every subcommand takes `--pool`, which overrides
[`x-incus-compose.backup.pool`](../../extras.md#backup). Bind mounts are not
backed up, [seeded](../../extras.md#volume-seeding) ones included - use a named
volume for anything worth keeping.

Each run copies the volume with a refresh, so only what changed moves, and then
snapshots the copy. The copies themselves are never deleted: they are the base
the next refresh sends a delta against.

## backup create

```
incus-compose backup create [SERVICE...]
```

| Option   | Description                                                              |
| -------- | ------------------------------------------------------------------------ |
| `--name` | Unique name for this run, shown by `list`                                |
| `--live` | Copy while the services run, which is crash-consistent rather than clean |
| `--pool` | Storage pool for the backup volumes                                      |

Without `--live` the services in scope are stopped for the copy and started
again afterwards.

## backup export

```
incus-compose backup export [SERVICE...] --directory DIR
```

| Option              | Description                                                              |
| ------------------- | ------------------------------------------------------------------------ |
| `--directory`, `-d` | Directory to write to; required                                          |
| `--overwrite`       | Replace the export already in the directory                              |
| `--name`            | Export this run instead of taking a temporary one                        |
| `--images`          | Export the images too                                                    |
| `--live`            | Copy while the services run, which is crash-consistent rather than clean |
| `--pool`            | Storage pool of the backup volumes                                       |

Without `--name` it takes a run as `create` does, stopping the services for it,
and deletes that run again afterwards. `--name` exports a run as it was taken,
so it goes with neither services nor `--live`.

`--images` adds the images the services run from, and those of an ic-healthd or
ic-dns sidecar living in the project (`scope: project`). It fails when one is
missing rather than pulling it.

The directory has to be empty or missing. `--overwrite` replaces the export in
it, once the new one is complete, and leaves files that are not part of it
alone. Until then both need room.

Every volume and every image stands alone, with a `.meta.json` describing it, so
deleting one's files leaves just that one out:

```
volume-vol-data.tar.gz
volume-vol-data.meta.json
image-docker-io-library-nginx-alpine-0123456789ab.tar.gz
image-docker-io-library-nginx-alpine-0123456789ab.rootfs.squashfs
image-docker-io-library-nginx-alpine-0123456789ab.meta.json
```

The files hold the project's data unencrypted, readable by their owner only.

## backup list

```
incus-compose backup list
```

| Option     | Description                                                        |
| ---------- | ------------------------------------------------------------------ |
| `--format` | table (default), compact, yaml, json; `,noheader` drops the header |
| `--pool`   | Storage pool to look in                                            |

`SIZE` is what the run's backup volumes occupy. Incus reports usage per volume
and not per restore point, so runs sharing a volume report the same figure, and
pools that do not track per-volume usage - `dir` among them - report `0B`.

## backup verify

```
incus-compose backup verify [TIMESTAMP]
```

| Option     | Description                                                        |
| ---------- | ------------------------------------------------------------------ |
| `--format` | table (default), compact, yaml, json; `,noheader` drops the header |
| `--pool`   | Storage pool to look in                                            |

Checks the newest run, or the one the timestamp names. Each volume reports `ok`,
`backup volume missing` or `restore point missing`, and the project is compared
against the run: a volume added since reads `not in this backup`, one removed
reads `no longer in the project`. Exits non-zero if any row is not `ok`, so it
works from a cron.

## backup restore

```
incus-compose backup restore [TIMESTAMP|NAME] [SERVICE...]
```

| Option              | Description                                                 |
| ------------------- | ----------------------------------------------------------- |
| `--directory`, `-d` | Restore what `backup export` wrote to this directory        |
| `--down`            | Remove the project's containers, networks and volumes first |
| `--name`            | Select backup by name instead of timestamp                  |
| `--volume`          | Restore only this volume (repeatable)                       |
| `--dry-run`         | Print what would be restored and stop                       |
| `--yes`             | Restore without asking; required without a terminal         |
| `--pool`            | Storage pool to restore from                                |

Restores the newest run unless a timestamp is given, or the named run when
`--name` is passed. This overwrites live data, so it refuses while any of the
services holding those volumes is running - stop them first with
`incus-compose stop`.

```bash
incus-compose stop
incus-compose backup restore --dry-run
incus-compose backup restore --yes
incus-compose backup restore --name daily --yes
incus-compose start
```

`--down` runs `down --volumes` first instead of refusing, and the restore
creates the volumes again. The question it asks names the volumes that go
without being in the backup. It is for the whole project, so it goes with
neither services nor `--volume`. The services stay down; start them with
`incus-compose up`.

A project that is gone is created.

### Restoring from files

```bash
incus-compose backup export --images -d ./export
# on the other host, next to the same compose file
incus-compose backup restore -d ./export
incus-compose up --pull never
```

Every checksum is verified before anything changes. Volumes are created in the
pool the compose file asks for, and Incus cannot write over an existing one, so
a project that has them needs `--down`. External volumes survive `--down`: one
that exists already is refused. A volume the compose file does not have is
skipped.

Images are loaded into the project, not into the cache, and skipped when the
project has them. An image that is there under the same name but differs is
replaced, or refused when the project shares its images with the default
project.

## backup delete

```
incus-compose backup delete [TIMESTAMP]
```

| Option        | Description                       |
| ------------- | --------------------------------- |
| `--keep-last` | Delete every run but the newest N |
| `--pool`      | Storage pool to delete from       |

Takes a timestamp or `--keep-last`, not both and not neither. It removes the
restore points and the run's manifest; the backup volumes stay, so the next
`create` is still a delta. Deleting the newest run therefore costs a full copy
next time, and says so.

## Environment variables

Flags given on the command line win. See
[Environment Variables](../../environment-variables.md) for the resolution order
and the flags that deliberately have none.

| Command          | Variable                                | Flag          | Description                          |
| ---------------- | --------------------------------------- | ------------- | ------------------------------------ |
| all              | `INCUS_COMPOSE_BACKUP_POOL`             | `--pool`      | Storage pool for backup volumes      |
| `backup export`  | `INCUS_COMPOSE_BACKUP_EXPORT_DIRECTORY` | `--directory` | Directory to write to                |
| `backup export`  | `INCUS_COMPOSE_BACKUP_EXPORT_IMAGES`    | `--images`    | Export the images too                |
| `backup list`    | `INCUS_COMPOSE_BACKUP_LIST_FORMAT`      | `--format`    | Output format                        |
| `backup verify`  | `INCUS_COMPOSE_BACKUP_VERIFY_FORMAT`    | `--format`    | Output format                        |
| `backup restore` | `INCUS_COMPOSE_BACKUP_RESTORE_VOLUME`   | `--volume`    | Restore only these volumes           |
| `backup delete`  | `INCUS_COMPOSE_BACKUP_DELETE_KEEP_LAST` | `--keep-last` | Delete every backup but the newest N |

`backup export --overwrite` and `backup restore --down`, `--yes` and `--dry-run`
have no variable - see the exceptions table in
[Environment Variables](../../environment-variables.md#cli-configuration).
