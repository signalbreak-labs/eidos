package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/signalbreak-labs/eidos/pkg/generator"
)

func main() {
	generator.EidosVersion = cliVersion()
	os.Exit(runEidos())
}

// runEidos runs the CLI with a context that the first interrupt cancels, so
// commands can stop cleanly (abort a download, leave the output directory
// untouched). A second interrupt ends the process immediately, in case a
// command does not react to the first.
func runEidos() int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	context.AfterFunc(ctx, stop)
	return runEidosWith(ctx, rootCmd, os.Stderr)
}

// runEidosWith executes cmd and writes any error to stderr, returning the exit
// code. It lets tests supply a synthetic command and a bytes.Buffer instead of
// mutating global os.Args/os.Stderr.
func runEidosWith(ctx context.Context, cmd *cobra.Command, stderr io.Writer) int {
	if err := cmd.ExecuteContext(ctx); err != nil {
		if _, writeErr := fmt.Fprintln(stderr, err); writeErr != nil {
			// Best-effort fallback: if the supplied writer fails, print to the
			// process stderr so the error is not lost entirely.
			_, _ = fmt.Fprintln(os.Stderr, err)
		}
		return 1
	}
	return 0
}
