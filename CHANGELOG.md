# Changelog

All notable changes to spark are documented here.
Format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/).

## [0.2.0] - 2026-12-14

### Added

- Windows support: `spark-core` Win32 backend (IpHelper owner tables for
  `ports`, Toolhelp snapshots + working-set memory for `ps`;
  snapshot/du/large were already cross-platform), one target-gated
  `windows-sys` dependency. Go CLI ported behind per-OS files (process
  groups/termination, raw terminal mode, pid kill). Verified by
  `cargo check --target x86_64-pc-windows-gnu` and
  `GOOS=windows go build`; not run-tested (no Windows execution on the
  dev box). macOS still reports `ports`/`procs` unsupported.
- `spark new <name> --template go|rust|ts` — project scaffolding from
  embedded templates (refuses non-empty targets), with `.env` sync
  from the template example, `git init` + staging (`--no-git` to skip),
  and a ready-made `spark.json` for `run`/`watch`
- `spark db check` — wire-protocol readiness probes for PostgreSQL
  (StartupMessage), Redis (PING/RESP AUTH) and MongoDB (OP_MSG hello,
  BSON), from `.env` URLs (credentials never printed) plus well-known
  local ports; `--timeout`, `--json`
- `spark ports --watch [--interval]` — live-refreshing port table in
  the alternate screen: new listeners marked `+`, just-closed listed
  for a frame, `q`/Ctrl-C quits (raw-mode terminal input)
- `spark doctor` extras: version-pin drift checks (`.tool-versions`,
  `mise.toml`, `.nvmrc` vs installed tools), local certificate expiry
  scan (x509; expired = fail, ≤30 days = warn, key PEMs skipped), and
  opt-in `--deep` outdated-dependency checks (Go/npm/bun/pnpm/cargo)
- zsh completions: flag completion fixed (strip subcommand word before
  `_arguments`); verified with pty-driven interactive zsh and bash
  completion simulation

## [0.1.0] - 2026-12-14

First release. Go CLI + Rust `spark-core` helper, stdlib-only on both
sides (offline builds, tiny binaries). Linux (reads `/proc`).

### Added

- `spark doctor` — toolchain/project/`.env`/git/dev-port health checks,
  with `--json` and `--strict`
- `spark ports` — listening ports with owning pid/process; guarded
  `--kill` (SIGTERM, confirmation unless `-y`, refuses pid ≤ 1 and self)
- `spark ps` — top processes by RSS
- `spark env check|sync` — `.env` vs `.env.example` key diffing
  (values never printed); sync refuses overwrite without `--force`
- `spark run` — multi-service runner from `spark.json` with prefixed
  colour logs, fail-fast teardown, SIGINT/SIGTERM propagation
- `spark watch` / `spark run --watch` — per-service restart on file
  change via `spark-core snapshot` polling + debouncing
- `spark clean` — finds/sizes regenerable dirs (`target/`,
  `node_modules/`, `.venv`, …) with guarded `--delete`; `--large`
  lists biggest files
- `spark completions <bash|zsh|fish>`
- Release tarball (`make dist`) + `install.sh`
