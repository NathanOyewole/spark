# spark ⚡

A small dev CLI that answers three everyday questions fast:

1. **“Is this project set up right?”** → `spark doctor`
2. **“Why is port 5173 busy / who owns it?”** → `spark ports`
3. **“Run my stack and show me all the logs”** → `spark run`

Plus `spark ps` (top processes by memory) and `spark env` (`.env` diff/sync).

## Architecture

```
spark (Go CLI, stdlib only)          spark-core (Rust; std + windows-sys
─────────────────────────────        ────────────────────────────
doctor / env / run / UX  ──TSV──▶    on Windows only)
                                     Linux: /proc/net/* parsing, socket
                                     inode → pid mapping, /proc/*/status
                                     Windows: IpHelper owner tables,
                                     Toolhelp snapshots + process memory
```

- **Go** owns the interface: flag parsing, config (`spark.json`), process
  supervision, `.env` diffing, git/toolchain checks, rendering.
- **Rust** owns the hot system work: on Linux parsing `/proc/net/*` and
  mapping socket inodes to owning processes via `/proc/<pid>/fd`, plus
  `/proc/*/status` memory scans; on Windows the equivalent Win32
  IpHelper/Toolhelp calls. Filesystem scanners (watch snapshots, clean
  sizing) are cross-platform std code. `ports`/`procs` on other
  platforms (e.g. macOS) report unsupported.
- The helper speaks a tiny tab-separated protocol; Go locates it via
  `$SPARK_CORE`, next to the `spark` binary, on `PATH`, or in the cargo
  `target/` dir. If it's missing, `doctor` falls back to dial-probing
  common ports (owner unknown) and `ports`/`ps` say so.
- **No third-party Go dependencies; Rust is std-only on Linux** (one
  target-gated `windows-sys` dependency for the Windows backend, same
  version as duosnap). Linux builds work offline; both binaries stay tiny.

## Commands

### `spark doctor [--dir DIR] [--json] [--strict] [--deep]`

Health-checks the project in `--dir` (default `.`):

- toolchains: git, go, cargo, rustc, bun, node, python3, docker, make
  (missing-but-required-by-detected-project-files is a **fail**)
- project detection (Go/Rust/JS/Python) and lockfile presence
- `.env` vs `.env.example`: missing/empty/duplicate keys (values never printed)
- git: branch, uncommitted files, commits behind upstream
- common dev ports (3000, 5173, 8000, 8080, 5432, 6379, 27017, 11434):
  free, or busy with the owning pid/process
- version pins: `.tool-versions`, `mise.toml`, `.nvmrc` vs the actually
  installed tool versions (drift is a warning, missing tool a fail;
  non-exact pins like `lts/iron` are noted but not matched)
- local certificates: project `*.pem`/`*.crt`/`*.cer`/`*.der` files are
  parsed (x509); expired/not-yet-valid is a **fail**, expiring within
  30 days or unparseable a warning. Key-only PEMs are skipped.
- `--deep` only: outdated dependencies per ecosystem (Go via
  `go list -m -u`, JS via `npm`/`bun`/`pnpm outdated`, Rust via
  `cargo outdated` if installed). Slower and may need network;
  never affects other checks when it can't run.

Exit code is `1` if any check **fails**; `--strict` makes warnings fail too.
`--json` emits the same checks for scripts/CI.

### `spark ports [FILTER] [--kill PORT] [-y] [--watch [--interval 1s]]`

Lists listening TCP/UDP sockets with owning pid + process (from
`spark-core`). `FILTER` matches the port or process name.

```
$ spark ports vite
PORT  PROTO  PID   PROCESS  ADDRESS
5173  tcp6   12345 bun      ::1
```

`spark ports --kill 5173` sends SIGTERM to the owner (asks first; `-y`
skips). It refuses pid ≤ 1 and spark's own pid.

`--watch` redraws the table live (alternate screen, `--interval`
refresh rate): listeners that just appeared are marked `+` (green on a
colour terminal) and just-closed ones are listed for a frame. Press
`q` or Ctrl-C to quit. Needs a terminal; can't combine with `--kill`.

### `spark ps [--limit N] [--sort mem|pid]`

Top processes by RSS (default 15), from `/proc/*/status`.

### `spark env check | sync [--dir DIR] [--force]`

- `check` — diff `.env` against `.env.example` (also `.env.sample` /
  `.env.template`): missing keys, empty values, duplicate keys, extra keys.
  Only key names are ever printed, never secret values.
- `sync` — create `.env` from the example file. Refuses to overwrite an
  existing `.env` unless `--force`, and keeps a `.env.bak.spark` backup.

### `spark run [--config FILE] [--no-failfast] [-- CMD...]`

Runs several services with prefixed, colour-coded logs. Put a
`spark.json` next to your services (see `spark.example.json`):

```json
{
  "failFast": true,
  "services": [
    { "name": "api", "dir": ".", "cmd": ["go", "run", "."] },
    { "name": "web", "dir": "frontend", "cmd": ["bun", "run", "dev"] }
  ]
}
```

- `dir` is relative to the config file; `env` is an optional map of extra
  environment variables; `cmd` is an argv array (no shell).
- With `failFast` (the default), the first service to exit stops the rest
  (SIGTERM to each process group, SIGKILL after 5s), and spark exits with
  that service's exit code. `--no-failfast` keeps the others running.
- Ctrl-C / SIGTERM stops everything the same way.
- One-off: `spark run -- go run .`

### `spark watch [--config FILE] [--dir DIR] [--interval 600ms] [--debounce 300ms] [--ignore NAME]... [-- CMD...]`

Everything `run` does, plus: when files change under a service's
directory, **only that service restarts** (SIGTERM its process group,
then start it again). `spark watch -- go run .` does the same for a
single command in `--dir` (default `.`).

- Polling is done by `spark-core snapshot` — a fast recursive walk
  reporting `(relpath, mtime_ns, size)` per file, skipping `.git`,
  `target`, `node_modules`, `.cache`, `__pycache__`, `.venv` (plus any
  `--ignore` names) and never following symlinks. Go diffs consecutive
  snapshots and debounces bursts (editors writing several files, or
  temp-file-plus-rename saves) before restarting.
- Why polling instead of inotify? No dependencies on either side,
  identical behaviour on WSL/network mounts, and the walk is cheap.

```
$ spark watch -- go run .
spark watch watching /home/you/api (services: go run .)
[go run .] listening on :8080
spark watch restarting go run .: main.go — 1 file(s) changed
[go run .] listening on :8080
```

### `spark clean [--dir DIR] [--delete] [-y] [--json]`

Finds regenerable directories — `target/`, `node_modules/`, `.venv`/`venv`,
`__pycache__`, `.cache`, `dist`, `build`, `.next`, `.nuxt`, `coverage`,
`.pytest_cache`, `.mypy_cache`, `.tox` — and reports each one's size and
file count (measured by `spark-core du`, largest first, no double-counting
of nested candidates).

```
$ spark clean
spark clean  /home/you/project
SIZE     FILES  DIR
4.0 MiB  2      target
2.0 MiB  2      node_modules

  2 candidate(s), 6.5 MiB reclaimable
```

`--delete` removes them after a confirmation (`-y` skips it). Deletion is
guarded: only allow-listed names, strictly inside `--dir`, real directories
— symlinks are never followed or removed, and `--dir` itself is refused.

`spark clean --large [--min MB] [--top N]` instead lists the largest
individual files (default ≥ 50 MiB, top 20) — list-only, never deletes.

### `spark db check [--dir DIR] [--timeout 2s] [--json]`

Probes PostgreSQL/Redis/MongoDB *readiness*, not just open ports: it
opens a TCP connection and speaks enough wire protocol to tell "ready"
from "accepting connections but not the expected service":

- PostgreSQL: StartupMessage → AuthenticationOk/requested = ready;
  ErrorResponse = warn (server up, probe startup rejected, with the
  server's message)
- Redis: `PING` → `+PONG`; `-NOAUTH` with a password from the URL is
 AUTHed (RESP) and re-pinged → ready (authenticated)
- MongoDB: OP_MSG `{hello}` → BSON reply with `ok: 1`, reports
  `maxWireVersion`

Targets come from `.env` URLs (`DATABASE_URL`, `REDIS_URL`, `MONGO_URL`,
`MONGODB_URI` — including `rediss://` TLS and `mongodb+srv://`) plus the
well-known local ports (5432/6379/27017) not already covered.
**Credentials are never printed** (targets display as `scheme://host:port`;
passwords are only used for the AUTH attempt). Connection refused /
timeout / DNS failure = `fail` (exit 1); answered-but-not-ready = `warn`.

### `spark new <name> --template go|rust|ts [--dir DIR] [--no-git]`

Scaffolds a ready-to-run project from an embedded template: manifest +
entry point, `.env.example` (synced to `.env`), `.gitignore`, and a
`spark.json` so `spark run`/`spark watch` work immediately. Unless
`--no-git`, it also runs `git init -b main` and stages everything
(`.env` stays gitignored).

```
$ spark new demoapp --template go
✓ created ./demoapp (go template, 6 files)
✓ created ./demoapp/.env — fill in real values
✓ git init (-b main) + staged all files — review, then commit
```

Generation **refuses to overwrite** a non-empty target directory.
Names must start with a letter and contain only letters, digits, `-`,
`_` (valid as a Go module, Cargo package, and directory name).
Templates render via `__SPARK_NAME__`/`__SPARK_MODULE__` token
replacement (files named `*.tmpl` lose the suffix — e.g. the Go
template's `go.mod.tmpl`, which must not create a nested module that
`//go:embed` would exclude).

## Build & install

```
make build      # ./spark + ./spark-core
make install    # both → ~/.local/bin
make test       # go vet/test + cargo test
make dist       # release tarball + sha256 in ./dist (spark, spark-core, docs, install.sh)
```

Extracting a release tarball and running `./install.sh` does the same
install. Shell completions: `spark completions bash >> ~/.bashrc`
(or `zsh` / `fish` equivalents).

Requires Go ≥ 1.23 and a Rust toolchain. Linux and Windows are
supported (`cargo check --target x86_64-pc-windows-gnu` passes; the
Windows binaries could not be run-tested from the Linux dev box —
no Windows execution available — so treat that backend as
compile-verified, runtime-unverified). macOS is not yet supported
(`ports`/`procs` report unsupported; the other commands work).

## Roadmap / ideas

- [x] `spark watch` — restart a service when files change (Rust helper
      snapshot polling, Go supervising, per-service restarts)
- [x] `spark new` — project scaffolding from templates
- [x] `spark clean` — find disk hogs (`target/`, `node_modules/`, …) with sizes
- [x] `spark db check` — probe Postgres/Redis/Mongo ports and speak enough
      protocol to report ready/not-accepting
- [x] `spark doctor` extras: mise/asdf version-file mismatches, outdated
      deps for the detected stack (`--deep`), expired local certs
- [x] shell completions (`spark completions bash|zsh|fish`)
- [x] `spark ports --watch` — live-refreshing port table
- [x] Windows `spark-core` back-end (Win32 IpHelper/Toolhelp via
      windows-sys; cross-compiles for x86_64-pc-windows-gnu)
- [ ] macOS `spark-core` back-end (`lsof`-style)

## Layout

```
main.go                     entry point
internal/cli/               subcommand dispatch & rendering
internal/doctor/            health checks
internal/envcheck/          .env parsing, diffing, sync
internal/helper/            spark-core discovery + TSV protocol
internal/runner/            spark.json multi-service runner + restarts
internal/watcher/           snapshot diffing & debounced change batches
internal/cleaner/           disk-hog candidates, sizes, guarded deletion
internal/dbprobe/           Postgres/Redis/Mongo wire-protocol probes
internal/scaffold/          project templates (embedded) + generation
internal/ui/                colour, tables, status marks
crates/spark-core/          Rust scanner (ports, procs, snapshot)
```
