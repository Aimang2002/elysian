// Command ops is the single entry point of Operations: it runs the manager
// daemon (serve) and, from WP2 on, the CLI clients.
package main

import (
	"fmt"
	"io"
	"os"

	"github.com/Aimang2002/operations/internal/version"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func usage(w io.Writer) {
	fmt.Fprintln(w, "usage: ops <command>")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "commands:")
	fmt.Fprintln(w, "  serve     run the manager daemon")
	fmt.Fprintln(w, "  version   print the version")
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		usage(stderr)
		return 2
	}
	switch args[0] {
	case "version", "--version", "-v":
		fmt.Fprintln(stdout, "ops", version.Version)
		return 0
	case "serve":
		return serve(args[1:], stderr)
	case "help", "--help", "-h":
		usage(stdout)
		return 0
	default:
		fmt.Fprintf(stderr, "ops: unknown command %q\n", args[0])
		usage(stderr)
		return 2
	}
}
