// Command gowire is a TypeScript content mapper for Go source files.
//
// TypeScript starts it as a child process and talks to it over stdio.
// The mapper protocol is not implemented yet; for now the binary only
// reports its version.
package main

import (
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/escalopa/gowire/internal/version"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("gowire", flag.ContinueOnError)
	fs.SetOutput(stderr)
	showVersion := fs.Bool("version", false, "print the version and exit")

	if err := fs.Parse(args); err != nil {
		return 2
	}

	if *showVersion {
		_, _ = fmt.Fprintln(stdout, version.Get())
		return 0
	}

	_, _ = fmt.Fprintln(stderr, "gowire: the content mapper protocol is not implemented yet")
	return 1
}
