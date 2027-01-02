// Command diskanner-tui opens the interactive storage explorer.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/ffrangit/diskanner/internal/scan"
	"github.com/ffrangit/diskanner/internal/store"
	"github.com/ffrangit/diskanner/internal/tui"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

func run(ctx context.Context, args []string, in *os.File, out, errOut io.Writer) int {
	flags := flag.NewFlagSet("diskanner-tui", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.Usage = func() {}
	budget := flags.Uint64("index-budget", store.DefaultBudget, "session index budget in bytes")
	workers := flags.Int("scan-workers", 1, "maximum workers observing one directory")
	writeUsage := func() error {
		var usage strings.Builder
		usage.WriteString("Usage: diskanner-tui [-index-budget BYTES] [-scan-workers N] [--] [PATH]\n")
		flags.SetOutput(&usage)
		flags.PrintDefaults()
		_, err := io.WriteString(errOut, usage.String())
		return err
	}
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			if writeUsage() != nil {
				return 1
			}
			return 0
		}
		fmt.Fprintf(errOut, "Invalid arguments: %q\n", err.Error())
		_ = writeUsage()
		return 2
	}
	if flags.NArg() > 1 {
		_ = writeUsage()
		return 2
	}
	if *workers < 1 || *workers > scan.MaxWorkers {
		fmt.Fprintf(errOut, "Scan workers must be between 1 and %d.\n", scan.MaxWorkers)
		return 2
	}
	if err := tui.Run(ctx, flags.Arg(0), scan.Options{IndexBudget: *budget, Workers: *workers}, in, out); err != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			return 130
		}
		// The terminal may also be the diagnostic destination.
		if errors.Is(err, tui.ErrTerminalOutput) {
			return 1
		}
		fmt.Fprintf(errOut, "Cannot run the interactive explorer: %q\n", err.Error())
		return 1
	}
	return 0
}
