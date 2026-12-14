package cli

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"spark/internal/envcheck"
	"spark/internal/scaffold"
	"spark/internal/ui"
)

// spark new <name> --template go|rust|ts — generate a ready-to-run project.

func cmdNew(args []string) int {
	fs := flag.NewFlagSet("new", flag.ContinueOnError)
	tmpl := fs.String("template", "", "template: "+strings.Join(scaffold.List(), "|"))
	dir := fs.String("dir", ".", "parent directory to create the project in")
	noGit := fs.Bool("no-git", false, "skip git init")
	// Interspersed parsing: `spark new <name> --template go` must work,
	// but flag.Parse stops at the first positional. Loop: parse flags,
	// take one positional, repeat.
	var rest []string
	for len(args) > 0 {
		if err := fs.Parse(args); err != nil {
			return 2
		}
		if fs.NArg() == 0 {
			break
		}
		rest = append(rest, fs.Arg(0))
		args = fs.Args()[1:]
	}
	if len(rest) != 1 {
		fmt.Fprintln(os.Stderr, "usage: spark new <name> --template go|rust|ts [--dir DIR] [--no-git]")
		return 2
	}
	name := rest[0]
	if *tmpl == "" {
		fmt.Fprintf(os.Stderr, "spark new: specify --template (%s)\n", strings.Join(scaffold.List(), "|"))
		return 2
	}
	if err := scaffold.ValidateName(name); err != nil {
		fmt.Fprintln(os.Stderr, "spark new:", err)
		return 2
	}
	files, err := scaffold.Generate(*tmpl, name, *dir)
	if err != nil {
		fmt.Fprintln(os.Stderr, "spark new:", err)
		return 1
	}
	dest := filepath.Join(*dir, name)
	fmt.Printf("%s created %s (%s template, %d files)\n", ui.Green("✓"), dest, *tmpl, len(files))
	for _, f := range files {
		fmt.Printf("    %s\n", f)
	}

	// .env from the template's example (keys only; fill in real values).
	if target, err := envcheck.Sync(dest, false); err == nil {
		fmt.Printf("%s created %s — fill in real values\n", ui.Green("✓"), target)
	} else if !envcheck.ErrExists(err) {
		fmt.Fprintf(os.Stderr, "%s env sync skipped: %v\n", ui.Yellow("⚠"), err)
	}

	if !*noGit {
		initGit(dest)
	}

	fmt.Printf("\nnext:\n  cd %s\n  spark doctor\n  spark run\n", dest)
	return 0
}

func initGit(dest string) {
	git, err := exec.LookPath("git")
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s git not found — skipped git init\n", ui.Yellow("⚠"))
		return
	}
	if out, err := exec.Command(git, "-C", dest, "init", "-b", "main").CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "%s git init failed: %s\n", ui.Yellow("⚠"), strings.TrimSpace(string(out)))
		return
	}
	if out, err := exec.Command(git, "-C", dest, "add", "-A").CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "%s git add failed: %s\n", ui.Yellow("⚠"), strings.TrimSpace(string(out)))
		return
	}
	fmt.Printf("%s git init (-b main) + staged all files — review, then commit\n", ui.Green("✓"))
}
