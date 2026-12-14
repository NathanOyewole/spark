// spark — a small dev CLI: doctor, ports, ps, env, run.
// The Go binary owns UX/orchestration; spark-core (Rust, crates/spark-core)
// owns fast /proc scanning. Stdlib-only on both sides.
package main

import (
	"os"

	"spark/internal/cli"
)

func main() {
	os.Exit(cli.Run(os.Args[1:]))
}
