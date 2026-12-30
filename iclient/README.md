# iclient

Concurrency-safe Incus REST API client, forked from
`github.com/lxc/incus/client` so multiple goroutines can share a connection
without per-connection mutable project/target state or shared event listeners.
Everything in this repository reaches Incus through `iclient`; nothing else
imports the upstream client.

## Upstream sync state

- **Last checked against**: `lxc/incus` `6572151ff8` (`v7.7.0-372-g6572151ff8`,
  2026-12-15)
- **Last upstream `client/` commit reviewed**: `7dbe29e81f`
  (`client: Keep alias descriptions on image upload and copy`, 2026-12-05)

### Applied from upstream

- `7dbe29e81f`: Preserve alias descriptions in `X-Incus-aliases` on image
  upload.
- `e931118a62`: Bound the TLS handshake timeout on raw SFTP upgrades.
- `8e0b2b9765`: Set websocket read limits on event (`ws.EventMessageMaxSize`)
  and exec control (`ws.ControlMessageMaxSize`) sockets.
- `5095a789f0`: Surface server `api.Response` errors on failed websocket
  handshakes.
- `abfe02abe9`: Fall back to `server.Environment.Certificate` in
  `GetConnectionInfo` when no server certificate was pinned.
- `1c234da02c`, `d34562e45e`: Resolve Unix sockets across `/run/incus` and
  `/var/lib/incus` (including `unix.socket.user`), probing only when multiple
  candidates exist.
- `a62d3b60ce`: Do not fall back to `/wait` reconnection when the event socket
  drops on a websocket operation.

### Intentionally not applied

- `5f5f918dc8` (exec output error reporting): Would widen `InstanceExecArgs`;
  not needed by current callers.
- `d0d00d428a`, `15e66a9ee2` (concurrent exec dial / late control): `iclient`
  dials `control` before fds `0/1/2`, avoiding the race.
- `39f88495f8` (keep exec stdin open): `iclient` does not forward stdin and
  closes fd `0` immediately for EOF.
- `dd7481892f` (response size limit for untrusted servers): Intended for
  `incusd` talking to untrusted image servers and VM agents.
- `a27828aca1`, `4269b6f210` (strip websocket secrets from events/queries):
  `iclient` already reads `fds` from the synchronous create response and does
  not do migrations.
- OIDC, OCI unpack, simplestreams, instance backups, migrations, `skipEvents`:
  Outside `iclient` scope.
