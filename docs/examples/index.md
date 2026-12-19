# Examples

- [caddy](caddy.md) - Caddy as a reverse-proxy front door, split in two: a
  host-facing instance and an internal one, sharing one certificate store.
- [gitea](gitea.md) - Gitea, a lightweight self-hosted Git service, backed by
  Postgres.
- [hugo](hugo.md) - Hugo is one of the most popular open-source static site
  generators: fast builds, no runtime dependencies.
- [immich](immich.md) - Immich, a self-hosted photo and video backup solution.
- [kimai](kimai.md) - Kimai, an open-source time-tracking application, backed by
  MariaDB.
- [leafwiki](leafwiki.md) - LeafWiki, a self-hosted wiki as a single Go binary,
  Markdown + SQLite on disk, no external database.
- [oci-registry-cache](oci-registry-cache.md) - One `ociregistry` instance as a
  pull-through cache for every upstream registry at once, with the reverse proxy
  naming the upstream per vhost.
- [pdns](pdns.md) - A split-horizon home resolver: `dnscrypt-proxy` as the
  client-facing resolver, PowerDNS as the authoritative server for the local
  zone, with PowerDNS-Admin and MariaDB behind it.
- [wikijs](wikijs.md) - Wiki.js, a modern wiki app, backed by Postgres.
