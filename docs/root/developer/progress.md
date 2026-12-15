---
date: 2026-08-27T23:33:11Z
dateCreated: 2026-07-05T01:03:26.331Z
description: Live progress reporting for image pulls and instance lifecycle - the client emits events, and a renderer turns them into terminal output.
editor: markdown
published: true
tags: null
title: Progress
leafwiki_id: pazuq_fvg
leafwiki_title: Progress
leafwiki_created_at: "2026-07-05T03:54:00Z"
leafwiki_updated_at: "2026-08-27T23:33:11Z"
leafwiki_creator_id: vOmfrlBDg
leafwiki_last_author_id: vOmfrlBDg
---

# Progress

Live progress reporting for long-running Incus operations (image pulls, instance
lifecycle). The client emits progress events; a renderer turns them into
terminal output.

## Data Flow

```mermaid
flowchart LR
    subgraph cl["client"]
        OP[Incus operation] --> AH["operation hook watches<br/>the update channel"]
        AH --> RP["reportProgress reads<br/>Metadata *_progress"]
        RP --> PG["Progress<br/>Percent, Text"]
        WAIT["in-client wait<br/>no Incus operation"] -->|emitProgress| PG
        FIN[action completes] --> HK[AddHookAfter]
    end

    subgraph cm["cmd/incus-compose"]
        HD[progressHandler callback]
        MD[markDone]
        REN[renderer paints a line]
        HD --> REN
        MD --> REN
    end

    PG --> HD
    HK --> MD
```

Two distinct signals feed a line, and they arrive on different paths:

- **Progress events** report mid-operation state via the handler callback.
- **Completion** is _not_ a progress event. It arrives as an after-hook, so the
  renderer also registers `AddHookAfter` to mark a line done. This is what lets
  quick actions (start, stop, delete) that never emit progress still report.

## Client Side

### SetProgressHandler

Register a callback for live operation progress; pass `nil` to disable.
Operations run in parallel, so the handler may be called concurrently and must
be safe for concurrent use.

```go
gc.SetProgressHandler(func(action client.Action, r client.Resource, _ client.Options, p client.Progress) {
    // render p for r
})
```

The handler is wired in through the operation hook: an Incus operation reports
as a channel of updates, and the hook forwards each one past `reportProgress` on
its way to the wait. That reads the operation Metadata for a key ending in
`_progress`, parses a `NN%` out of it, and invokes the handler. With no handler
registered the channel is passed straight through, so nothing is copied.

Not every wait is an Incus operation. In-client waits that block without an
operation (e.g. an instance blocking on a dependency's health) call
`emitProgress` to push a synthetic `Progress{Percent: -1, Text: ...}` straight
to the handler, so the line shows a spinner with status instead of stalling
silently. It lands on the acting resource's current line (same action key), so
the wait and the operation that follows share one line.

### Progress

```go
type Progress struct {
    Percent int    // 0-100, or -1 when the operation reports no percentage
    Text    string // raw status text from Incus, empty when none
}
```

Two sources, two shapes:

- **Native images** report a real percentage (`"rootfs: 42% (3.10MB/s)"`):
  `Percent` is set and `Text` carries the transfer speed.
- **OCI image pulls** emit only status text
  (`"Retrieving OCI image from registry"`): `Percent` is -1 because the registry
  download runs as an opaque skopeo subprocess with no byte or percentage
  feedback. Render these with a spinner, not a bar.

## Renderer (`internal/progress` and `cmd/incus-compose/progress.go`)

The rendering engine lives in `internal/progress`, and
`cmd/incus-compose/progress.go` is a thin adapter bridging `client` hooks and
callbacks to `progress.Processor`:

```go
progress := newProgressRenderer(args.Writer, progressMode(ctx), noColor, "up")
progress.Start(ctx, c)
defer progress.Stop(c)
```

`Start` activates the processor with the operation header name (e.g. `up`,
`down`, `pull`), registers the client's `SetProgressHandler` callback plus
`AddHookBefore`/`AddHookAfter` hooks, and - in TTY and JSON modes - routes
`SwapStderr` through `proc.Writer()` so log lines never corrupt the live block.
`Stop` detaches the progress handler, calls `proc.Done(!hasError)` (flushing any
trailing partial log line and painting the final frame), and restores stderr.

### Output Modes

Selected via `--progress` (`INCUS_COMPOSE_PROGRESS`, default `auto`):

- **Auto** (default) - uses TTY when `out` is a real terminal and neither `CI`
  nor `TERM=dumb` is set; otherwise falls back to Plain.
- **TTY** - single-write diffed screen repaints on a 100ms ticker,
  `[+] <op> done/total` header, display-cell width truncation (`go-runewidth`),
  terminal height clamping (` ... N more`), progress bars, and per-row elapsed
  timers. Uses Unicode glyphs when color is enabled and pure ASCII when
  `NO_COLOR` or `--ansi never` is set.
- **Plain** - line-oriented deduplicated output with no cursor control; logs
  stay on stderr.
- **JSON** - Docker Compose compatible NDJSON events (`id`, `status`, `text`,
  `details`, `percent`), with log lines emitted as JSON log records.
- **Quiet** - silences progress rows; logs stay on stderr.

### Row Identity and Lifecycle

Rows are keyed per resource (`<kind> <name>`, with formatted byte size when the
resource reports `Size() > 0`). As a resource moves through actions in a single
command (e.g. `ensure` then `start` during `up`), the same row transitions in
place (`Ensuring` -> `Ensured` -> `Starting` -> `Started`). Warnings
(`client.Error` with `Severity() <= slog.LevelWarn`) render with warning status
without marking the run failed; other errors mark the row failed and preserve
error state on `Stop`.

### Log Interleaving

In TTY and JSON modes, `SwapStderr` routes slog output into `proc.Writer()`,
which buffers partial writes until `\n` (and flushes any trailing partial line
on `Done`). In TTY mode, each completed log line erases the live block, prints
the line above it, and repaints the block below.

### Concurrency

Operations run in parallel, so `handle`, `markStart`, and `markDone` synchronize
lifecycle state on the adapter's mutex while `internal/progress` guards tree and
screen state with its own mutex. `Stop` releases the adapter mutex before
waiting for the TTY ticker goroutine to exit.

## See Also

- [Hooks](/developer/client/hooks) - the after-hook that drives completion
- [Image](/developer/client/image) - image pull progress (native vs OCI)
