# Hugo serve

`hugo server` with live reload: edit a file in `data/` and the page in your
browser updates. For a built site served by nginx, see [`hugo`](../hugo/).

## The example

A single `hugo` service runs `hugo server` on `/data`. `data/` is mounted with
`x-incus-compose.sync: true`, so the instance works on a volume that mirrors the
directory. Anything in that volume which is not in `data/` is deleted - see
[Volume sync](../../docs/extras.md#volume-sync).

No ports are published; you reach the instance on its own address.

## Usage

Start the service and the watcher:

```bash
incus-compose up --watch
```

This keeps running, so open a second shell in the same directory and get the IP
address of the instance:

```bash
incus-compose list
```

Open `http://<IP>:1313/` and edit a file, for example
`data/content/posts/first.md`. The change is copied into the instance and the
page reloads.

Press `Ctrl+C` in the first shell to stop the service.

See [Watch](../../docs/cli-reference/watch.md) for more.
