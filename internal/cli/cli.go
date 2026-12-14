// Package cli dispatches spark subcommands.
// Exit codes: 0 ok, 1 check/operation failure, 2 usage error.
package cli

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"spark/internal/cleaner"
	"spark/internal/doctor"
	"spark/internal/envcheck"
	"spark/internal/helper"
	"spark/internal/runner"
	"spark/internal/ui"
	"spark/internal/watcher"
)

const Version = "0.1.0"

func Run(args []string) int {
	if len(args) == 0 {
		printHelp()
		return 2
	}
	switch args[0] {
	case "help", "-h", "--help":
		printHelp()
		return 0
	case "version", "-v", "--version":
		fmt.Printf("spark %s\n", Version)
		return 0
	case "doctor":
		return cmdDoctor(args[1:])
	case "ports":
		return cmdPorts(args[1:])
	case "ps":
		return cmdPS(args[1:])
	case "env":
		return cmdEnv(args[1:])
	case "run":
		return cmdRun(args[1:])
	case "watch":
		return cmdWatch(args[1:])
	case "clean":
		return cmdClean(args[1:])
	case "completions":
		return cmdCompletions(args[1:])
	case "db":
		return cmdDB(args[1:])
	case "new":
		return cmdNew(args[1:])
	default:
		fmt.Fprintf(os.Stderr, "spark: unknown command %q\n\n", args[0])
		printHelp()
		return 2
	}
}

func printHelp() {
	fmt.Print(`spark — a small dev CLI (doctor · ports · ps · env · run · watch · clean)

Usage:
  spark doctor [--dir DIR] [--json] [--strict] [--deep]
      Health-check this project: toolchains, project files, .env vs
      .env.example, git state, common dev ports, version pins
      (.tool-versions/mise.toml/.nvmrc) and local certificate expiry.
      Exit 1 if any check fails (--strict: warnings also fail).
      --deep also reports outdated dependencies (slower/network).
  spark ports [--kill PORT|-y] [--watch [--interval 1s]] [FILTER]
      List listening ports + owning processes (via spark-core).
      FILTER matches port or process name. --kill PORT terminates the
      owner of PORT (asks first unless -y). --watch redraws live:
      new listeners marked +, just-closed listed, q/Ctrl-C quits.
  spark ps [--limit N] [--sort mem|pid]
      Top processes by memory (default limit 15).
  spark env check [--dir DIR]
      Diff .env against .env.example (missing/empty/duplicate keys).
      Values are never printed.
  spark env sync [--dir DIR] [--force]
      Create .env from the example file. Refuses to overwrite unless
      --force (keeps a .bak.spark backup).
  spark run [--config FILE] [--no-failfast] [--watch] [-- CMD ARGS...]
      Run services from spark.json with prefixed logs, or a single
      command after --. Ctrl-C stops everything (SIGTERM, then SIGKILL).
      --watch restarts a service when files under its directory change.
  spark watch [--config FILE] [--dir DIR] [--interval 600ms]
              [--debounce 300ms] [--ignore NAME]... [-- CMD ARGS...]
      Like "run --watch": restart on change. With -- CMD it watches
      --dir (default "."). Skips .git, target, node_modules, .cache,
      __pycache__, .venv (plus any --ignore names); polls via spark-core.
  spark clean [--dir DIR] [--delete] [-y] [--json]
      Find regenerable dirs (target/, node_modules/, .venv, dist, …)
      with sizes. --delete removes them after confirmation (-y skips).
  spark clean --large [--min MB] [--top N]
      List the largest files under DIR instead (never deletes).
  spark db check [--dir DIR] [--timeout 2s] [--json]
      Probe PostgreSQL/Redis/MongoDB readiness over the wire (not just
      open ports), from .env URLs plus well-known local ports.
      Exit 1 if any target is down.
  spark new <name> --template go|rust|ts [--dir DIR] [--no-git]
      Scaffold a new project (refuses non-empty targets), sync .env
      from the template example, and git init + stage everything.
  spark completions <bash|zsh|fish>
      Print a shell completion script (e.g. >> ~/.bashrc).
  spark version

Examples:
  spark doctor
  spark ports vite
  spark ports --kill 5173
  spark run
  spark run -- go run .
  spark watch --config spark.json --ignore dist
  spark watch -- go run .
`)
}

// ---- doctor ---------------------------------------------------------------

func cmdDoctor(args []string) int {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	dir := fs.String("dir", ".", "project directory")
	wantJSON := fs.Bool("json", false, "machine-readable output")
	strict := fs.Bool("strict", false, "warnings also cause exit 1")
	deep := fs.Bool("deep", false, "also check for outdated dependencies (slower, may need network)")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	var ports []helper.Port
	if helper.Available() {
		ports, _ = helper.Ports() // nil on error -> dial-probe fallback
	}
	checks := doctor.RunDeep(*dir, ports, *deep)
	ok, warn, fail := doctor.Summary(checks)

	if *wantJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(map[string]any{
			"dir": *dir, "checks": checks,
			"summary": map[string]int{"ok": ok, "warn": warn, "fail": fail},
		})
	} else {
		fmt.Printf("%s  %s\n", ui.Bold("spark doctor"), ui.Dim(*dir))
		for _, c := range checks {
			fmt.Printf("  %s  %-14s %s\n", ui.Mark(c.Status), c.Name, c.Detail)
			if c.Hint != "" && c.Status != "ok" {
				fmt.Printf("      %s %s\n", ui.Dim("→"), c.Hint)
			}
		}
		fmt.Printf("\n  %s ok · %s warn · %s fail\n",
			ui.Green(strconv.Itoa(ok)), ui.Yellow(strconv.Itoa(warn)), ui.Red(strconv.Itoa(fail)))
	}
	if fail > 0 || (*strict && warn > 0) {
		return 1
	}
	return 0
}

// ---- ports ----------------------------------------------------------------

func cmdPorts(args []string) int {
	fs := flag.NewFlagSet("ports", flag.ContinueOnError)
	killPort := fs.Int("kill", 0, "kill the process listening on this port")
	yes := fs.Bool("y", false, "do not ask for confirmation")
	watch := fs.Bool("watch", false, "live-refreshing table (new listeners marked +, q/Ctrl-C quits)")
	interval := fs.Duration("interval", time.Second, "refresh interval for --watch (e.g. 500ms)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	filter := strings.Join(fs.Args(), " ")
	if *watch && *killPort != 0 {
		fmt.Fprintln(os.Stderr, "spark ports: --watch and --kill cannot be combined")
		return 2
	}
	if *watch {
		return cmdPortsWatch(filter, *interval)
	}
	ports, err := helper.Ports()
	if err != nil {
		fmt.Fprintln(os.Stderr, "spark ports:", err)
		return 1
	}
	if *killPort != 0 {
		return killByPort(ports, *killPort, *yes)
	}
	var rows [][]string
	rows = append(rows, []string{ui.Bold("PORT"), ui.Bold("PROTO"), ui.Bold("PID"), ui.Bold("PROCESS"), ui.Bold("ADDRESS")})
	shown := 0
	for _, p := range ports {
		line := fmt.Sprintf("%d %s %s", p.Port, p.Process, p.Addr)
		if filter != "" && !strings.Contains(strings.ToLower(line), strings.ToLower(filter)) {
			continue
		}
		rows = append(rows, []string{
			strconv.Itoa(p.Port), p.Proto, strconv.Itoa(p.Pid), p.Process, p.Addr,
		})
		shown++
	}
	if shown == 0 {
		fmt.Println("no listening ports" + filterSuffix(filter))
		return 0
	}
	fmt.Print(ui.Table(rows))
	return 0
}

func filterSuffix(f string) string {
	if f == "" {
		return ""
	}
	return " matching " + strconv.Quote(f)
}

func killByPort(ports []helper.Port, port int, yes bool) int {
	var owners []helper.Port
	for _, p := range ports {
		if p.Port == port {
			owners = append(owners, p)
		}
	}
	if len(owners) == 0 {
		fmt.Printf("nothing is listening on port %d\n", port)
		return 1
	}
	seen := map[int]bool{}
	for _, o := range owners {
		if o.Pid == 0 {
			fmt.Printf("port %d is busy but spark-core could not identify the owner\n", port)
			return 1
		}
		if o.Pid <= 1 || o.Pid == os.Getpid() {
			fmt.Printf("refusing to kill pid %d (%s) — looks like a system/your own process\n", o.Pid, o.Process)
			return 1
		}
		if seen[o.Pid] {
			continue
		}
		seen[o.Pid] = true
		if !yes {
			fmt.Printf("kill pid %d (%s) listening on %d? [y/N] ", o.Pid, o.Process, port)
			var ans string
			fmt.Scanln(&ans)
			if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(ans)), "y") {
				fmt.Println("aborted")
				return 1
			}
		}
		if err := syscall.Kill(o.Pid, syscall.SIGTERM); err != nil {
			fmt.Fprintf(os.Stderr, "kill pid %d: %v\n", o.Pid, err)
			return 1
		}
		fmt.Printf("sent SIGTERM to pid %d (%s)\n", o.Pid, o.Process)
	}
	return 0
}

// ---- ps -------------------------------------------------------------------

func cmdPS(args []string) int {
	fs := flag.NewFlagSet("ps", flag.ContinueOnError)
	limit := fs.Int("limit", 15, "rows to show")
	sortBy := fs.String("sort", "mem", "mem | pid")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	procs, err := helper.Procs()
	if err != nil {
		fmt.Fprintln(os.Stderr, "spark ps:", err)
		return 1
	}
	switch *sortBy {
	case "pid":
		sort.Slice(procs, func(i, j int) bool { return procs[i].Pid < procs[j].Pid })
	case "mem":
		// spark-core already returns memory-descending.
	default:
		fmt.Fprintf(os.Stderr, "spark ps: unknown --sort %q (want mem|pid)\n", *sortBy)
		return 2
	}
	if *limit > 0 && len(procs) > *limit {
		procs = procs[:*limit]
	}
	rows := [][]string{{ui.Bold("PID"), ui.Bold("PROCESS"), ui.Bold("RSS"), ui.Bold("STATE")}}
	for _, p := range procs {
		rows = append(rows, []string{strconv.Itoa(p.Pid), p.Process, humanKB(p.RSSKB), p.State})
	}
	fmt.Print(ui.Table(rows))
	return 0
}

func humanKB(kb uint64) string {
	switch {
	case kb >= 1024*1024:
		return fmt.Sprintf("%.1f GiB", float64(kb)/(1024*1024))
	case kb >= 1024:
		return fmt.Sprintf("%.1f MiB", float64(kb)/1024)
	default:
		return fmt.Sprintf("%d KiB", kb)
	}
}

// ---- env ------------------------------------------------------------------

func cmdEnv(args []string) int {
	if len(args) == 0 {
		args = []string{"check"}
	}
	switch args[0] {
	case "check":
		return cmdEnvCheck(args[1:])
	case "sync":
		return cmdEnvSync(args[1:])
	default:
		fmt.Fprintf(os.Stderr, "spark env: unknown subcommand %q (want check|sync)\n", args[0])
		return 2
	}
}

func cmdEnvCheck(args []string) int {
	fs := flag.NewFlagSet("env check", flag.ContinueOnError)
	dir := fs.String("dir", ".", "project directory")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	examplePath := envcheck.ExamplePath(*dir)
	if examplePath == "" {
		fmt.Printf("no .env.example/.env.sample in %s — nothing to check against\n", *dir)
		return 1
	}
	envPath := filepath.Join(*dir, ".env")
	if _, err := os.Stat(envPath); err != nil {
		fmt.Printf(".env missing (example: %s)\n", filepath.Base(examplePath))
		fmt.Println("run `spark env sync` to create it")
		return 1
	}
	ex, err1 := envcheck.Parse(examplePath)
	env, err2 := envcheck.Parse(envPath)
	if err1 != nil || err2 != nil {
		fmt.Fprintln(os.Stderr, "spark env check: parse error")
		return 1
	}
	d := envcheck.Compare(ex, env)
	section := func(title string, keys []string, mark string) {
		if len(keys) == 0 {
			return
		}
		fmt.Printf("%s %s (%d)\n", mark, title, len(keys))
		for _, k := range keys {
			fmt.Printf("    %s\n", k)
		}
	}
	section("missing from .env", d.Missing, ui.Yellow("⚠"))
	section("empty values in .env", d.Empty, ui.Yellow("⚠"))
	section("duplicate keys in .env", d.Duplicates, ui.Yellow("⚠"))
	section("in .env but not in example", d.Extra, ui.Dim("·"))
	if d.Clean() && len(d.Extra) == 0 {
		fmt.Printf("%s .env matches %s (%d keys)\n", ui.Green("✓"), filepath.Base(examplePath), len(env.ByKey))
		return 0
	}
	if d.Clean() {
		fmt.Printf("%s .env is usable (extra keys above are probably fine)\n", ui.Green("✓"))
		return 0
	}
	return 1
}

func cmdEnvSync(args []string) int {
	fs := flag.NewFlagSet("env sync", flag.ContinueOnError)
	dir := fs.String("dir", ".", "project directory")
	force := fs.Bool("force", false, "overwrite existing .env (backup kept)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	target, err := envcheck.Sync(*dir, *force)
	if err != nil {
		if envcheck.ErrExists(err) {
			fmt.Fprintln(os.Stderr, "spark env sync:", err)
			return 1
		}
		fmt.Fprintf(os.Stderr, "spark env sync: no .env.example/.env.sample in %s\n", *dir)
		return 1
	}
	fmt.Printf("%s created %s from the example — fill in real values\n", ui.Green("✓"), target)
	return 0
}

// ---- run / watch ----------------------------------------------------------

type stringList []string

func (s *stringList) String() string { return strings.Join(*s, ",") }
func (s *stringList) Set(v string) error {
	*s = append(*s, v)
	return nil
}

type runFlags struct {
	config     string
	noFailFast bool
	watch      bool
	dir        string
	interval   time.Duration
	debounce   time.Duration
	ignores    stringList
}

func addRunFlags(fs *flag.FlagSet, f *runFlags, withWatch bool) {
	fs.StringVar(&f.config, "config", "", "path to spark.json")
	fs.BoolVar(&f.noFailFast, "no-failfast", false, "keep other services running when one exits")
	if withWatch {
		fs.BoolVar(&f.watch, "watch", false, "restart services when files under their directory change")
	}
	fs.StringVar(&f.dir, "dir", ".", "directory to run/watch (single-command mode)")
	fs.DurationVar(&f.interval, "interval", watcher.DefaultInterval, "watch poll interval (e.g. 600ms, 1s)")
	fs.DurationVar(&f.debounce, "debounce", watcher.DefaultDebounce, "wait for writes to go quiet before restarting")
	fs.Var(&f.ignores, "ignore", "directory name to skip while watching (repeatable)")
}

// splitDashDash splits args on the first "--" (everything after is a command).
func splitDashDash(args []string) (before, tail []string) {
	for i, a := range args {
		if a == "--" {
			return args[:i], args[i+1:]
		}
	}
	return args, nil
}

func cmdRun(args []string) int {
	args, tail := splitDashDash(args)
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	var f runFlags
	addRunFlags(fs, &f, true)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	return runServices("run", f, tail)
}

func cmdWatch(args []string) int {
	args, tail := splitDashDash(args)
	fs := flag.NewFlagSet("watch", flag.ContinueOnError)
	var f runFlags
	addRunFlags(fs, &f, false)
	f.watch = true
	if err := fs.Parse(args); err != nil {
		return 2
	}
	return runServices("watch", f, tail)
}

// runServices is the shared engine behind `run` and `watch`.
func runServices(cmdName string, f runFlags, tail []string) int {
	var cfg runner.Config
	if len(tail) > 0 {
		cfg = runner.Config{Services: []runner.Service{{Cmd: tail, Dir: f.dir}}}
	} else {
		configPath := f.config
		if configPath == "" {
			configPath = runner.DefaultConfigPath(".")
		}
		if configPath == "" {
			fmt.Fprintf(os.Stderr, "spark %s: no spark.json found — create one, or use `spark %s -- <cmd...>`\n", cmdName, cmdName)
			return 2
		}
		loaded, err := runner.LoadConfig(configPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "spark %s: %v\n", cmdName, err)
			return 1
		}
		cfg = loaded
	}
	// Sanity: every service binary should exist before we start anything.
	for _, s := range cfg.Services {
		if _, err := exec.LookPath(s.Cmd[0]); err != nil && !strings.Contains(s.Cmd[0], "/") {
			fmt.Fprintf(os.Stderr, "spark %s: %s: command %q not found on PATH\n", cmdName, s.Label(), s.Cmd[0])
			return 1
		}
	}
	if !f.watch {
		return runner.Run(cfg, f.noFailFast)
	}
	if !helper.Available() {
		fmt.Fprintf(os.Stderr, "spark %s: needs spark-core for file watching — run `make build` (or set SPARK_CORE)\n", cmdName)
		return 1
	}
	return runWatching(cfg, f)
}

// buildRoots groups service indices by absolute working directory.
func buildRoots(cfg runner.Config) []watcher.Root {
	var roots []watcher.Root
	byPath := map[string]int{}
	for i, s := range cfg.Services {
		abs, err := filepath.Abs(s.Dir)
		if err != nil {
			abs = s.Dir
		}
		if j, ok := byPath[abs]; ok {
			roots[j].Services = append(roots[j].Services, i)
			continue
		}
		byPath[abs] = len(roots)
		roots = append(roots, watcher.Root{Path: abs, Services: []int{i}})
	}
	return roots
}

func runWatching(cfg runner.Config, f runFlags) int {
	roots := buildRoots(cfg)
	restartCh := make(chan int, len(cfg.Services)+1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	for _, r := range roots {
		labels := make([]string, len(r.Services))
		for i, idx := range r.Services {
			labels[i] = cfg.Services[idx].Label()
		}
		fmt.Fprintf(os.Stderr, "%s watching %s (services: %s)\n",
			ui.Yellow("spark watch"), r.Path, strings.Join(labels, ", "))
	}

	go func() {
		_ = watcher.Watch(ctx, roots, f.interval, f.debounce, watcher.HelperSnapshot(f.ignores),
			func(c watcher.Change) {
				labels := make([]string, len(c.Services))
				for i, idx := range c.Services {
					labels[i] = cfg.Services[idx].Label()
				}
				fmt.Fprintf(os.Stderr, "%s restarting %s: %s\n",
					ui.Yellow("spark watch"), strings.Join(labels, ", "), watcher.FormatChange(c))
				for _, idx := range c.Services {
					select {
					case restartCh <- idx:
					case <-ctx.Done():
						return
					}
				}
			})
	}()

	return runner.RunWithOptions(cfg, runner.Options{NoFailFast: f.noFailFast, RestartCh: restartCh})
}

// ---- clean ----------------------------------------------------------------

func cmdClean(args []string) int {
	fs := flag.NewFlagSet("clean", flag.ContinueOnError)
	dir := fs.String("dir", ".", "directory to scan")
	del := fs.Bool("delete", false, "delete the listed candidates (asks first)")
	yes := fs.Bool("y", false, "do not ask for confirmation")
	large := fs.Bool("large", false, "list largest files instead of candidate dirs")
	minMB := fs.Uint64("min", 50, "minimum size in MiB for --large")
	top := fs.Int("top", 20, "rows to show for --large")
	jsonOut := fs.Bool("json", false, "machine-readable output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *large && *del {
		fmt.Fprintln(os.Stderr, "spark clean: --delete is not supported with --large (arbitrary files are never auto-deleted)")
		return 2
	}
	if !helper.Available() {
		fmt.Fprintln(os.Stderr, "spark clean: needs spark-core — run `make build` (or set SPARK_CORE)")
		return 1
	}
	if *large {
		return cmdCleanLarge(*dir, *minMB, *top, *jsonOut)
	}
	return cmdCleanCandidates(*dir, *del, *yes, *jsonOut)
}

func cmdCleanCandidates(dir string, del, yes, jsonOut bool) int {
	cands, abs, err := cleaner.FindCandidates(dir)
	if err != nil {
		fmt.Fprintln(os.Stderr, "spark clean:", err)
		return 1
	}
	total := cleaner.TotalSize(cands)
	if jsonOut {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(map[string]any{
			"dir": abs, "candidates": cands, "total_bytes": total,
		})
		return 0
	}
	if len(cands) == 0 {
		fmt.Printf("nothing to clean under %s — no target/, node_modules/, .venv, dist/… found\n", abs)
		return 0
	}
	fmt.Printf("%s  %s\n", ui.Bold("spark clean"), ui.Dim(abs))
	rows := [][]string{{ui.Bold("SIZE"), ui.Bold("FILES"), ui.Bold("DIR")}}
	for _, c := range cands {
		rows = append(rows, []string{cleaner.FormatBytes(c.Size), strconv.FormatUint(c.Files, 10), c.Rel})
	}
	fmt.Print(ui.Table(rows))
	fmt.Printf("\n  %d candidate(s), %s reclaimable\n", len(cands), cleaner.FormatBytes(total))
	if !del {
		fmt.Println("  re-run with --delete to remove them")
		return 0
	}
	if !yes {
		fmt.Printf("delete all %d candidate(s), freeing %s? [y/N] ", len(cands), cleaner.FormatBytes(total))
		var ans string
		fmt.Scanln(&ans)
		if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(ans)), "y") {
			fmt.Println("aborted")
			return 1
		}
	}
	freed := uint64(0)
	failures := 0
	for _, c := range cands {
		if err := cleaner.Delete(abs, c); err != nil {
			fmt.Fprintf(os.Stderr, "  %s %s: %v\n", ui.Red("✗"), c.Rel, err)
			failures++
			continue
		}
		fmt.Printf("  %s deleted %s (%s)\n", ui.Green("✓"), c.Rel, cleaner.FormatBytes(c.Size))
		freed += c.Size
	}
	fmt.Printf("\n  freed %s\n", cleaner.FormatBytes(freed))
	if failures > 0 {
		return 1
	}
	return 0
}

func cmdCleanLarge(dir string, minMB uint64, topN int, jsonOut bool) int {
	files, abs, err := cleaner.FindLarge(dir, minMB<<20)
	if err != nil {
		fmt.Fprintln(os.Stderr, "spark clean:", err)
		return 1
	}
	if topN > 0 && len(files) > topN {
		files = files[:topN]
	}
	if jsonOut {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(map[string]any{"dir": abs, "files": files})
		return 0
	}
	if len(files) == 0 {
		fmt.Printf("no files >= %s MiB under %s\n", strconv.FormatUint(minMB, 10), abs)
		return 0
	}
	fmt.Printf("%s  %s (>= %d MiB)\n", ui.Bold("spark clean --large"), ui.Dim(abs), minMB)
	rows := [][]string{{ui.Bold("SIZE"), ui.Bold("FILE")}}
	for _, f := range files {
		rows = append(rows, []string{cleaner.FormatBytes(f.Size), f.Rel})
	}
	fmt.Print(ui.Table(rows))
	return 0
}
