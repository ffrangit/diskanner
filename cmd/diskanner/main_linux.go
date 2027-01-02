// Command diskanner prints the observed totals for one scan root.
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

	"github.com/ffrangit/diskanner/internal/analysis"
	"github.com/ffrangit/diskanner/internal/scan"
	"github.com/ffrangit/diskanner/internal/store"
)

func main() {
	// Report closed pipes through the same exit codes as other output errors.
	signal.Ignore(syscall.SIGPIPE)
	ctx, stop := interruptContext()
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

func interruptContext() (context.Context, func()) {
	ctx, cancel := context.WithCancel(context.Background())
	interrupts := make(chan os.Signal, 2)
	done := make(chan struct{})
	signal.Notify(interrupts, os.Interrupt)
	go func() {
		select {
		case <-done:
			return
		case <-interrupts:
			cancel()
		}
		select {
		case <-done:
		case <-interrupts:
			os.Exit(130)
		}
	}()
	return ctx, func() {
		signal.Stop(interrupts)
		close(done)
		cancel()
	}
}

func run(ctx context.Context, args []string, out, errOut io.Writer) int {
	flags := flag.NewFlagSet("diskanner", flag.ContinueOnError)
	// flag can write unescaped argument text before returning the error.
	flags.SetOutput(io.Discard)
	flags.Usage = func() {}
	budget := flags.Uint64("index-budget", store.DefaultBudget, "session index budget in bytes")
	workers := flags.Int("scan-workers", 1, "maximum workers observing one directory")
	writeUsage := func() error {
		var usage strings.Builder
		usage.WriteString("Usage: diskanner [-index-budget BYTES] [-scan-workers N] [--] PATH\n")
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
	if flags.NArg() != 1 {
		_ = writeUsage()
		return 2
	}
	if *workers < 1 || *workers > scan.MaxWorkers {
		fmt.Fprintf(errOut, "Scan workers must be between 1 and %d.\n", scan.MaxWorkers)
		return 2
	}
	path := flags.Arg(0)
	s, err := scan.Run(ctx, path, scan.Options{IndexBudget: *budget, Workers: *workers})
	if err != nil {
		fmt.Fprintf(errOut, "Scan stopped: %q\n", err.Error())
	}
	root, ok := s.Index.Entry(store.Root)
	if !ok {
		if errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
			return 130
		}
		return 1
	}
	coverage := "Complete"
	if root.Partial || err != nil {
		coverage = "Partial"
	}
	_, writeErr := fmt.Fprintf(out, "Root: %q\nCoverage: %s\nEntries: %d\nAllocated: %s\nApparent: %s\nIssues: %d\nSkipped mounts: %d\n",
		path, coverage, s.Index.Len(), metric(root.Total.Allocated, root.Total.Missing&analysis.MissingAllocated != 0),
		metric(root.Total.Apparent, root.Total.Missing&analysis.MissingApparent != 0), s.Issues, s.SkippedMounts)
	if root.Issue != store.OK {
		fmt.Fprintln(errOut, root.Issue)
	}
	if writeErr != nil {
		fmt.Fprintf(errOut, "Cannot write scan summary: %q\n", writeErr.Error())
	}
	if errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
		return 130
	}
	if coverage == "Partial" || writeErr != nil {
		return 1
	}
	return 0
}

func metric(n uint64, missing bool) string {
	if missing {
		return "Unavailable"
	}
	return fmt.Sprintf("%d B", n)
}
