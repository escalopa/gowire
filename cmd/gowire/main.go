// Command gowire is a TypeScript content mapper for Go source files.
//
// TypeScript (tsc or the language server) starts it as a child process and
// talks to it with JSON-RPC over stdin/stdout. It is not meant to be run by
// hand. Logs go to stderr, which TypeScript shows when TS_CONTENT_MAPPER_DEBUG
// is set (CLI) or the "TypeScript 7" output channel is at Trace level (editor).
//
// Environment:
//
//	GOWIRE_LOG_LEVEL   debug, info, warn or error (default info)
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"

	"github.com/escalopa/gowire/internal/mapper"
	"github.com/escalopa/gowire/internal/rpc"
	"github.com/escalopa/gowire/internal/version"
)

func main() {
	os.Exit(run(context.Background(), os.Args[1:], os.Stdin, os.Stdout, os.Stderr, os.Getenv))
}

func run(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer, getenv func(string) string) int {
	fs := flag.NewFlagSet("gowire", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		_, _ = fmt.Fprintf(stderr, "Usage: gowire [-version]\n\n"+
			"gowire is a TypeScript content mapper. TypeScript starts it and talks to it over\n"+
			"stdin/stdout; see https://github.com/escalopa/gowire for setup.\n\n")
		fs.PrintDefaults()
	}
	showVersion := fs.Bool("version", false, "print the version and exit")

	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 0 {
		_, _ = fmt.Fprintf(stderr, "gowire: unexpected arguments: %v\n", fs.Args())
		fs.Usage()
		return 2
	}
	if *showVersion {
		_, _ = fmt.Fprintln(stdout, version.Get())
		return 0
	}

	var level slog.Level
	if v := getenv("GOWIRE_LOG_LEVEL"); v != "" {
		if err := level.UnmarshalText([]byte(v)); err != nil {
			_, _ = fmt.Fprintf(stderr, "gowire: invalid GOWIRE_LOG_LEVEL %q: %v\n", v, err)
			return 2
		}
	}
	logger := slog.New(slog.NewTextHandler(stderr, &slog.HandlerOptions{Level: level}))

	if isTerminal(stdin) {
		_, _ = fmt.Fprintln(stderr, "gowire: waiting for JSON-RPC messages on stdin. gowire is normally started by TypeScript, not by hand.")
	}

	logger.Info("starting", "version", version.Get())
	server := &rpc.Server{
		Handler: mapper.New(mapper.Placeholder{}, logger).Mux(),
		Logger:  logger,
	}
	if err := server.Serve(ctx, stdin, stdout); err != nil {
		logger.Error("stopped", "error", err)
		return 1
	}
	logger.Info("stdin closed, exiting")
	return 0
}

func isTerminal(r io.Reader) bool {
	f, ok := r.(*os.File)
	if !ok {
		return false
	}
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}
