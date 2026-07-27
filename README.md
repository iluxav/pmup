# pmup

A tiny process supervisor for local development. Run background services, keep
them alive, scale them to N instances behind one port, tail their logs. Single
static Go binary — no daemon to bootstrap, no config files to hand-write.

```bash
pmup up api --port 3000 -- go run ./cmd/api   # registers and starts in one go
pmup up api -s 4
curl localhost:3000        # round-robins across all 4 instances
pmup log api -f
```

Think `pm2` without Node, or `systemd` without unit files. Unix only (Linux
and macOS).

## Install

```bash
curl -fsSL https://raw.githubusercontent.com/iluxav/pmup/main/install.sh | sh
```

The installer verifies checksums and honours `PMUP_VERSION=vX.Y.Z` to pin a
release. It also installs a `pm` alias (skipped if a different `pm` is
already on your PATH), so `pm up api -s 4` works too.

## Commands

```
pmup up   [name] [-s N] [--port N] [--dir PATH] [--log PATH] [-e K=V] [-- <cmd...>]
                                  start (alias: start)
pmup down    [name]               stop    (alias: stop)
pmup re      [name]               restart (alias: restart)
pmup scale   <name> <n>
pmup ls      [--json]
pmup log     <name>[.i] [-f] [-n N]   (alias: logs)
pmup rm      <name>
```

- `pmup up` with a command after `--` registers the app first (or updates
  its definition — a running app is restarted onto the new one). Without a
  command it starts what's stored. There is no separate `add` step.
- Bare `pmup` is `pmup ls`.
- Omitting `[name]` on `up`/`down`/`re` acts on **all** apps.
- `pmup up -- <cmd...>` with no name infers it from the current directory name.
- Everything after `--` is your command, opaque to pmup. pmup never compiles
  or installs anything.

## Ports and scaling

`--port 3000` with scale 4 gives the router port 3000 and the instances
3001–3004 — always a contiguous block, so your bookmarks survive restarts.
`localhost:3000` is always the app, whether scale is 1 or 10.

Every port is probed before anything starts, and conflicts are named:

```
$ pmup up api -s 4
error: port 3002 in use by pid 4471 (postgres)
  api needs 3001-3004; nothing started
```

Each instance gets its identity in the environment:

```
PORT=3001  PMUP_INSTANCE=0  PMUP_INSTANCES=4  PMUP_APP=api
```

Use `if PMUP_INSTANCE == 0` guards for crons, migrations, and background
workers — at N>1 they otherwise run N times.

For apps that cannot read `PORT`, template the args:

```bash
pmup up api --port 3000 -- ./my-bin --listen :{{.Port}}
```

## How it works

One detached supervisor process per instance, plus one router per app — no
central daemon. Liveness is a kernel `flock` held for the supervisor's
lifetime, so there are no stale pidfiles and nothing to clean up after a
crash. A crash-looping app is stopped after 5 starts in 10 seconds and marked
`failed` in `pmup ls`.

App definitions live in your platform's per-user config directory — one JSON
file per app: `~/Library/Application Support/pmup/apps/<name>.json` on macOS,
`~/.config/pmup/apps/<name>.json` on Linux (`$XDG_CONFIG_HOME` overrides).
Locks live in `$XDG_RUNTIME_DIR`/`$TMPDIR`, logs in `~/.local/state/pmup/`
(capped at ~10MB each). `--log PATH` at registration redirects an app's log
to a file of your choice (relative paths resolve against the app's dir);
instance 0 writes to the exact path, instance N to `name.N.ext`, or use a
`{{.Instance}}` template in the path for full control.

The working directory and environment are snapshotted when the app is
registered, so a later bare `pmup up` behaves the same from any terminal,
any day.

## Behaviours to know about (correct, not bugs)

- **Round-robin is per-request, not per-connection.** One page load sprays
  its requests across all instances. In-memory sessions and in-process caches
  will appear to randomly vanish — that is the N>1 bug class surfacing in
  development instead of production, working as intended.
- **WebSockets pin to one instance** at upgrade time and stay for the
  connection's life. A WS-heavy app effectively will not round-robin.
- **Broadcast breaks at N>1.** Instance 0 fans out only to its own clients.
  Use a shared bus (Redis pub/sub, NATS, Postgres `LISTEN/NOTIFY`) to work
  scaled.
- **Graceful shutdown does not drain hijacked connections.** Go's
  `http.Server.Shutdown` will not wait for WebSockets unless the app tracks
  and closes them itself.
- **Apps with local SQLite, unguarded schedulers, or in-memory state break at
  N>1.** Scale them back to 1, or fix the app.
- **`PMUP_INSTANCES` reflects the scale at each instance's start.** After
  `pmup scale`, surviving instances keep the old value until restarted —
  refreshing it would mean killing instances that scaling deliberately
  leaves alone.

The router is a loopback-only development proxy: no TLS, no clustering, no
active health checks — and pmup is not a file watcher, build tool, or
container runtime.

## Development

```bash
go test -race -short ./...   # unit + integration (spawns real processes)
go test -race ./...          # includes the 60s WebSocket idle test
```

See `AGENTS.md` for the design rationale and invariants before changing
process management, port, or router code.
