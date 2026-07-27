# AGENTS.md — pmup

Guidance for AI agents and contributors working in this repo. Read this before writing code.

---

## What pmup is

A tiny process supervisor for local development. Run background services, keep them
alive, scale them to N instances behind one port, tail their logs. Single static Go
binary, no daemon to bootstrap, no config files to hand-write.

```bash
pmup up api --port 3000 -- go run ./cmd/api   # registers and starts
pmup up api -s 4
curl localhost:3000        # round-robins across all 4
pmup log api -f
```

Think `pm2` without Node, or `systemd` without unit files. The target user is one
developer on one laptop.

## What pmup is not

Do not build these. Each was considered and rejected on purpose:

| Not                        | Why                                                                                                                                                                                                                                                           |
| -------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| A file watcher             | `watchexec` and `entr` already do this well. Out of scope.                                                                                                                                                                                                    |
| A central daemon           | Nothing to bootstrap, nothing to version, nothing to orphan apps when it dies. Per-app supervisors instead.                                                                                                                                                   |
| A production load balancer | The router is loopback-only, single-client. No TLS, no HTTP/2, no active health checks, no clustering.                                                                                                                                                        |
| A build tool               | pmup never compiles, installs, or resolves anything. `pmup up api -- go run ./cmd/api` treats `go run ./cmd/api` as an opaque command. Language-coupling is how process managers rot — pmgo hardwired `$GOPATH/src` and stopped working when modules landed. |
| A container runtime        | No namespaces, no cgroups, no images.                                                                                                                                                                                                                         |
| A boot system              | `pmup boot` shells out to systemd-user / launchd. We do not write our own init integration.                                                                                                                                                                   |
| Cross-platform to Windows  | Unix only. `flock`, `setsid`, process groups, `ExtraFiles` all assume it.                                                                                                                                                                                     |

When a feature request arrives, check this table first.

---

## Prior art, and where pmup is actually new

Roughly 70% of this codebase — detaching, liveness, group teardown, backoff, log
tailing — is ground that `supervisord`, `systemd`, `overmind`, `process-compose`,
and `pmgo` have all covered. **Treat that 70% as solved.** If something there is
hard, the answer is almost certainly already written down; go read how an existing
supervisor did it rather than inventing.

The remaining 30% — port allocation, `PORT`/`PMUP_INSTANCE` injection, the
round-robin router, scale diffing — is the part with no off-the-shelf equivalent
for arbitrary binaries, and where design judgement is actually required.

Why that gap exists is worth understanding: PM2 offers exactly this, but its cluster
mode is Node's `cluster` module, which passes the listener fd inside the runtime.
That is why it needs no code changes _for Node_ and cannot work for anything else.
Every runtime-level free lunch is language-specific. For an arbitrary binary,
somebody has to write the proxy. That proxy is pmup's reason to exist — protect it.

Specific lessons taken from pmgo (fork of topfreegames/apm, ~640 stars, dormant
since 2020):

- It couples to `$GOPATH/src` and compiles your source. We never build anything.
- It runs a central daemon (`pmgo kill` terminates it). We use per-app supervisors.
- It has no concept of a port, so no scale and no routing. That is our whole delta.
- It ships no release binaries; install is `go get`, which stopped installing
  binaries in Go 1.17. Prebuilt artifacts and `install.sh` are v1 scope, not polish.

---

## Design principles

1. **Short commands beat discoverable ones.** This is a tool used dozens of times a
   day by someone who already knows it. Optimize for the hundredth use, not the first.
2. **Predictable beats clever.** Port 3000 means port 3000 whether scale is 1 or 10.
   Never let a flag silently change which URL the user hits.
3. **Fail loudly and specifically.** `bind: address already in use` is a bad error.
   `port 3000 held by pid 8821 (node)` is a good one. Error message quality is a
   feature here, not polish.
4. **The supervisor stays dumb.** It waits, restarts, and dies. No parsing, no
   network, no plugins. Code that does nothing rarely crashes.
5. **Prefer the kernel over bookkeeping.** `flock` over pidfile validation, process
   groups over process trees, `$TMPDIR` over reboot-cleanup logic.

---

## CLI grammar

Verb-first, always. `pmup <verb> [name] [flags]`.

The `pmup <name> <verb>` shape (e.g. `pmup api restart`) is **rejected** — it cannot
distinguish an app named `stop` from the stop verb, and it breaks the moment someone
adds a service named `ls`.

```
pmup up   [name] [-s N] [--port N] [--dir PATH] [-e K=V] [-- <cmd...>]
                                  start   (alias: start)
pmup down    [name]               stop    (alias: stop)
pmup re      [name]               restart (alias: restart)
pmup scale   <name> <n>
pmup ls
pmup log     <name> [-f] [-n N]   (alias: logs)
pmup rm      <name>
pmup boot    <name> on|off        run at login
```

There is no separate `add` verb: `pmup up` with a command after `--`
registers the app (or updates its definition, restarting a running app onto
the new one) and starts it; without a command it starts the stored spec.
Definition flags (`--port`/`--dir`/`-e`) without a command are rejected —
they only mean something alongside the command they describe.

### DX rules

- Bare `pmup` is `pmup ls`.
- Omitting `[name]` on `up`/`down`/`re` acts on **all** apps.
- `pmup up -- <cmd...>` with no name infers it from the current directory name.
- `--` separates pmup flags from the command. Everything after it is opaque.
- `-s` is `--scale`. Short flags for the things typed most: `-s`, `-f`, `-n`, `-e`.
- Exit non-zero on failure, and keep stdout parseable — `pmup ls --json` must exist
  for scripting.

### Reserved words

`add up down re start stop restart scale ls log logs rm boot help version` plus
anything prefixed `__` (`add` stays reserved even though the verb is gone).
Reject these as app names at registration time with a clear message.

### Hidden verbs

`pmup __supervise <name> <instance>` and `pmup __router <name>` are internal re-exec
targets. Hide from help. Never document as user-facing.

---

## Architecture

```
pmup up api -s 4
   │
   ├── spawn ── pmup __router api        binds :3000, round-robins
   ├── spawn ── pmup __supervise api 0   holds flock, owns child on :3001
   ├── spawn ── pmup __supervise api 1                            :3002
   ├── spawn ── pmup __supervise api 2                            :3003
   └── spawn ── pmup __supervise api 3                            :3004
        (CLI exits immediately; supervisors are detached and setsid'd)
```

One supervisor per instance. No central process. `pmup ls` discovers state by
scanning the state directory and probing locks.

### State layout

```
$CONFIG/pmup/apps/<name>.json            spec: cmd, args, cwd, env, port, scale
$RUNDIR/pmup/<name>.<i>.lock             flock target + pid/port/start metadata
$RUNDIR/pmup/<name>.router.lock
~/.local/state/pmup/<name>.<i>.log
```

`$CONFIG` is the platform's per-user app config dir (`os.UserConfigDir`):
`~/Library/Application Support` on macOS, `~/.config` on Linux;
`$XDG_CONFIG_HOME` overrides on both. One JSON file per app — no shared
config file to corrupt or merge.

`$RUNDIR` is `$XDG_RUNTIME_DIR` on Linux, `$TMPDIR` on macOS (per-user, and cleared
often enough that stale state cannot survive a reboot). Never use bare `/tmp` —
it is world-writable and shared.

---

## Invariants

Breaking any of these reintroduces a bug that was already reasoned about. Do not
"simplify" past them without reading the rationale.

### Process management

**Use `flock` for liveness. Never trust a stored PID.**
The supervisor opens its lock file and holds `LOCK_EX | LOCK_NB` for its entire
life. The kernel releases it on death — no cleanup path, no staleness check, no
PID-reuse race where `pmup down` kills a stranger that inherited PID 4242.
Liveness is defined as _"can I acquire the lock?"_ If yes, it is dead, regardless
of what the file says. This also gives free mutual exclusion against double-starts.

**Re-exec, never `fork`.**
The Go runtime is multithreaded; only the calling thread survives `fork()`, so the
child comes up with a broken scheduler. Detach by re-executing our own binary with
a hidden verb:

```go
cmd := exec.Command(self, "__supervise", name, strconv.Itoa(i))
cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
cmd.Stdin = nil
cmd.Stdout, cmd.Stderr = logFile, logFile
cmd.Start()   // deliberately no Wait
```

**`Setsid: true`, and kill the process group.**
`kill(pid)` reaps the shell wrapper and leaves the real server holding the port —
the exact frustration this tool exists to remove. `Setsid` makes the supervisor a
group leader; teardown is `syscall.Kill(-pgid, SIGTERM)`, grace period, then
`SIGKILL`. A process ignoring TERM must never hang the supervisor forever.

**Snapshot `cwd` and env at registration time (the `up` that carries the
command), not at every start.**
Otherwise starting from a different terminal three days later silently produces a
different `PATH`, a missing `DATABASE_URL`, or relative paths resolving elsewhere.
Store an absolute cwd and an absolute resolved binary path in the spec.

**Crash-loop breaker.**
Fixed ~1s restart delay is fine locally. But more than 5 starts in 10 seconds means
give up, mark the instance `failed`, and stop. Without this one bad build pins a
core until the user notices the fan.

### Ports and scaling

**Contiguous block from a single base.** `--port 3000` with scale 4 gives
3001–3004 to the instances and 3000 to the router. Never auto-scan for arbitrary
free ports — `3000, 3001, 3007, 3009` breaks bookmarks on every restart.
Predictable beats available.

**Pre-flight the whole range, then start.** Probe every port before spawning
anything. Half-started is the worst outcome:

```
$ pmup up api -s 4
error: port 3002 in use by pid 4471 (postgres)
  api needs 3001-3004; nothing started
```

**Diagnose conflicts by name.** Resolve the holder via `/proc/net/tcp` + `/proc/*/fd`
on Linux, `lsof -ti:PORT` on macOS. If pmup manages the offender, say so and suggest
the fix. This is one of the highest-value features in the tool; treat it as core.

**Always run the router when `--port` is set — even at scale 1.**
Skipping it at scale 1 saves one process and one loopback hop, but then
`pmup scale api 4` has to move the app off 3000 and restart it. Consistency of
"localhost:3000 is always the app" is worth more than the hop.

**Instance identity is mandatory.** Every child gets:

```
PORT=3001
PMUP_INSTANCE=0
PMUP_INSTANCES=4
PMUP_APP=api
```

Not cosmetic. At N>1, cron jobs, migrations, and background workers all run N times.
Apps need `if PMUP_INSTANCE == 0` guards, and cannot write them if we do not say.

**Template flags for apps that do not read `PORT`.** Support `{{.Port}}` and
`{{.Instance}}` substitution in args at spawn time:

```bash
pmup up api --port 3000 -- ./my-bin --listen :{{.Port}}
```

**Scale down drains, never kills.** SIGTERM the highest-index instances first, wait
the grace period, then SIGKILL. Remove them from the router pool _before_ signalling.

### Router

Loopback-only reverse proxy, ~60 lines of `net/http/httputil`. Round-robin with
passive health marking.

```go
func (p *pool) ServeHTTP(w http.ResponseWriter, r *http.Request) {
    ts := p.snapshot()
    if len(ts) == 0 {
        http.Error(w, "no instances running", 503)
        return
    }
    start, now := int(p.next.Add(1)), time.Now().UnixNano()
    for i := range ts {
        t := ts[(start+i)%len(ts)]
        if now < t.downTill.Load() {
            continue
        }
        // ... proxy; on ErrorHandler mark downTill = now+2s and try next
    }
    http.Error(w, "all instances down", 503)
}
```

**`WriteTimeout` must stay 0.** It applies to the whole hijacked connection, so any
non-zero value silently severs every WebSocket and SSE stream at that deadline. Use
`ReadHeaderTimeout` for protection instead.

**`FlushInterval = -1`.** Immediate flush, required for SSE and streaming responses.

**Retry only when nothing has been written.** `ErrorHandler` fires on dial failure
before bytes hit the wire, which is safe. Once `WriteHeader` has been called, failover
is impossible — track it and bail.

**Never replay non-idempotent bodies.** Retry only when `r.Body == http.NoBody`, or
buffer bodies under ~1MB. Silently re-POSTing is worse than a 502.

**Any `ResponseWriter` wrapper must forward `Hijack` and `Flush`.** A wrapper that
does not satisfy `http.Hijacker` fails WebSocket upgrades with a confusing 500.
Simplest correct approach: skip the wrapper entirely on requests carrying `Upgrade`.

```go
func (w *tracker) Hijack() (net.Conn, *bufio.ReadWriter, error) {
    return w.ResponseWriter.(http.Hijacker).Hijack()
}
```

**The router tracks scale changes.** Rebuild the target pool when instance locks
appear or disappear. Polling the state dir once a second is acceptable — this is a
local tool, not a control plane.

### Logs

- Per-instance files. Merged view is a read-time concern (`pmup log api` interleaves
  and prefixes with instance ID; `pmup log api.2` shows one).
- Cap at ~10MB and truncate. No rotation library for v1.
- `pmup log -f` is likely the single most-used command. Build it in v1, not later.

---

## Known behaviours to document, not fix

These surprise users but are correct. They belong in the README, not the issue tracker.

- **Round-robin is per-request, not per-connection.** One page load sprays its assets
  across all instances. In-memory sessions and in-process caches will appear to
  randomly vanish — that is the N>1 bug class surfacing, working as intended.
- **WebSockets pin to one instance** at upgrade time and stay for the connection's
  life. A WS-heavy app effectively will not round-robin.
- **Broadcast breaks at N>1.** Instance 0 fans out only to its own clients. Apps need
  a shared bus (Redis pubsub, NATS, Postgres `LISTEN/NOTIFY`) to work scaled.
- **`http.Server.Shutdown` does not drain hijacked connections.** Graceful shutdown
  will not wait for WebSockets unless the app tracks and closes them itself.
- **Apps with local SQLite, unguarded schedulers, or in-memory state break at N>1.**

---

## `pmup boot` — delegate, do not implement

Generate a unit and hand off. Never write our own boot mechanism.

**Linux** — systemd user unit at `~/.config/systemd/user/pmup@.service`, then
`systemctl --user enable pmup@<name>`. Critically: user units start at _login_, not
boot. `pmup boot <name> on` must also run `loginctl enable-linger $USER` and say so.

**macOS** — plist in `~/Library/LaunchAgents/dev.pmup.<name>.plist`, then
`launchctl bootstrap gui/$UID <plist>`.

Both need `pmup up <name> --foreground`, which runs the supervisor in the
foreground so the init system can track it.

---

## Repo layout

```
cmd/pmup/main.go
internal/cli/          verb dispatch, flags, output formatting
internal/spec/         app spec load/save, env+cwd snapshot, templating
internal/state/        paths, flock, liveness, instance discovery
internal/supervise/    the __supervise loop
internal/router/       the __router proxy
internal/portcheck/    pre-flight probing + holder identification
install.sh
.goreleaser.yaml
.github/workflows/ci.yml
.github/workflows/release.yml
```

**Dependencies: keep near zero.** `golang.org/x/sys` for `Flock`. Everything else
should be stdlib. A CLI framework is not required for ~10 verbs — hand-rolled
dispatch with `flag` keeps the binary small and the help output exactly as designed.

---

## Testing

Concurrency and signals are where this breaks, so:

- **Race detector on everything.** `go test -race ./...` in CI, non-negotiable —
  the router pool is read on every request and written on every scale change.
- **Integration tests spawn real processes.** Use a `testdata/` fixture binary that
  respects `PORT`, reports `PMUP_INSTANCE` on `/whoami`, and can be told to hang,
  crash on start, or ignore SIGTERM.
- **Must-have cases:** double `up` is rejected by the flock; `down` kills a child
  behind a shell wrapper; a SIGTERM-ignoring child is SIGKILLed after grace;
  crash-looping trips the breaker; scale up then down leaves no orphans; the router
  fails over when an instance dies; a WebSocket survives 60s with no timeout cut.
- **Isolate state.** Every test sets `XDG_CONFIG_HOME`, `XDG_STATE_HOME`, and
  `TMPDIR` to a `t.TempDir()`. Tests must never touch the developer's real apps.
- CI matrix: `ubuntu-latest` and `macos-latest`, current Go plus one behind.

---

## Release and install

### Tagging

`git tag v1.2.3 && git push --tags` triggers `release.yml`. Build with **GoReleaser**
— it handles the matrix, checksums, archives, and release notes in one config.

Targets: `linux/amd64`, `linux/arm64`, `darwin/amd64`, `darwin/arm64`.
Static, CGO off, trimmed, version stamped:

```yaml
builds:
  - env: [CGO_ENABLED=0]
    goos: [linux, darwin]
    goarch: [amd64, arm64]
    flags: [-trimpath]
    ldflags:
      - -s -w -X main.version={{.Version}} -X main.commit={{.ShortCommit}}
checksum:
  name_template: checksums.txt
```

Workflow needs `permissions: contents: write` and `fetch-depth: 0` on checkout so
GoReleaser can read tag history.

### install.sh

Served from the repo root, run as `curl -fsSL https://.../install.sh | sh`.
Requirements:

- **POSIX `sh`, not bash.** It runs in whatever the user has.
- Detect via `uname -s` / `uname -m`; normalise `x86_64`→`amd64`, `aarch64`/`arm64`→`arm64`.
- Resolve the latest tag from the GitHub releases API, or honour `PMUP_VERSION`.
- **Verify the checksum against `checksums.txt`.** A piped-to-shell installer that
  skips verification is not acceptable in a public repo.
- Install to `/usr/local/bin` if writable, else `~/.local/bin`, and warn if the
  chosen directory is not on `PATH`.
- Fail with a clear message on unsupported platform — never a partial install.
- `set -eu`, download to a temp dir, `trap` cleanup.
- Print the installed version and a one-line next step on success.

No Homebrew tap: the checksummed `install.sh` covers macOS well enough, and
a tap means a second repo and a cross-repo push token to babysit. Decided
against it after v0.0.1.

---

## v1 definition of done

```
pmup up (register+start) / down / re / ls / log / scale / rm
supervisor:  flock, re-exec, setsid, group kill, backoff, crash breaker
router:      round-robin, passive health, WS + SSE correct
ports:       base + contiguous block, pre-flight, named conflict diagnosis
release:     tagged binaries for 4 targets, checksummed install.sh
```

`pmup boot` ships after. It is the least-used verb in a local-dev tool — nobody
needs their API server launching at login.

## Style

- Errors read as advice, lowercase, no stack traces at the CLI boundary. Suggest the
  fixing command whenever one exists.
- `ls` output is aligned columns, human-first; `--json` for machines.
- No colour when stdout is not a TTY.
- Comment the _why_ on anything in the Invariants list, with a pointer back here.
  The next reader will otherwise assume it can be simplified.

# Tech Instructions

- Test driven - only critical paths, dont over engineer it
- Dont commit to git, I will do it
- Dont dump everything in one file, but also dont over split it
- Check for existing 3rd party libraries if exist, before hand writing yourself and "inventing the whell" - alway read the recent docs
