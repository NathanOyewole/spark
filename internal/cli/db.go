package cli

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"spark/internal/dbprobe"
	"spark/internal/envcheck"
	"spark/internal/ui"
)

// spark db check — probe PostgreSQL/Redis/MongoDB readiness over the wire.

func cmdDB(args []string) int {
	if len(args) > 0 && args[0] != "check" && args[0] != "-h" && args[0] != "--help" {
		// Allow flags directly: `spark db --json`
		if len(args[0]) == 0 || args[0][0] != '-' {
			fmt.Fprintf(os.Stderr, "spark db: unknown subcommand %q (want check)\n", args[0])
			return 2
		}
	}
	if len(args) > 0 && args[0] == "check" {
		args = args[1:]
	}
	fs := flag.NewFlagSet("db check", flag.ContinueOnError)
	dir := fs.String("dir", ".", "directory to read .env from")
	timeout := fs.Duration("timeout", 2*time.Second, "per-target timeout (e.g. 500ms, 2s, 5s)")
	jsonOut := fs.Bool("json", false, "machine-readable output")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	// Targets: .env URLs first, then well-known local ports not covered.
	var values map[string]string
	if f, err := envcheck.Parse(filepath.Join(*dir, ".env")); err == nil {
		values = make(map[string]string, len(f.ByKey))
		for k, e := range f.ByKey {
			values[k] = e.Value // internal only; never printed
		}
	}
	envTargets, warnings := dbprobe.TargetsFromEnv(values)
	targets := dbprobe.MergeTargets(envTargets)

	results := make([]dbprobe.Result, len(targets))
	var wg sync.WaitGroup
	for i, t := range targets {
		wg.Add(1)
		go func(i int, t dbprobe.Target) {
			defer wg.Done()
			results[i] = dbprobe.Probe(t, *timeout)
		}(i, t)
	}
	wg.Wait()

	ordered := append(append([]dbprobe.Result{}, warnings...), results...)
	ok, warn, fail := 0, 0, 0
	for _, r := range ordered {
		switch r.Status {
		case "ok":
			ok++
		case "warn":
			warn++
		case "fail":
			fail++
		}
	}

	if *jsonOut {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(map[string]any{
			"dir": *dir, "results": ordered,
			"summary": map[string]int{"ok": ok, "warn": warn, "fail": fail},
		})
	} else {
		fmt.Printf("%s  %s\n", ui.Bold("spark db check"), ui.Dim(*dir))
		rows := [][]string{{ui.Bold("SERVICE"), ui.Bold("TARGET"), ui.Bold("STATUS"), ui.Bold("DETAIL")}}
		for _, r := range ordered {
			rows = append(rows, []string{r.Service, r.Target, ui.Mark(r.Status) + " " + r.Status, r.Detail})
		}
		fmt.Print(ui.Table(rows))
		fmt.Printf("\n  %s ok · %s warn · %s fail\n",
			ui.Green(strconv.Itoa(ok)), ui.Yellow(strconv.Itoa(warn)), ui.Red(strconv.Itoa(fail)))
	}
	if fail > 0 {
		return 1
	}
	return 0
}
