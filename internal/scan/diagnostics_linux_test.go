package scan

import (
	"errors"
	"fmt"
	"os"
	"runtime/trace"
	"strconv"
	"testing"

	"github.com/ffrangit/diskanner/internal/scan/linuxfs"
	"github.com/ffrangit/diskanner/internal/store"
)

// TestPreparedScanDiagnostics runs scans against an existing immutable fixture.
// Use one repetition for tracing and several for CPU profiling.
func TestPreparedScanDiagnostics(t *testing.T) {
	root := os.Getenv("DISKANNER_SCAN_DIAG_ROOT")
	if root == "" {
		t.Skip("set DISKANNER_SCAN_DIAG_ROOT to a prepared fixture")
	}
	entries, err := strconv.Atoi(os.Getenv("DISKANNER_SCAN_DIAG_ENTRIES"))
	must(t, err)
	workers, err := strconv.Atoi(os.Getenv("DISKANNER_SCAN_WORKERS"))
	must(t, err)
	repetitions := 1
	if value := os.Getenv("DISKANNER_SCAN_DIAG_REPETITIONS"); value != "" {
		repetitions, err = strconv.Atoi(value)
		must(t, err)
	}
	if entries < 1 || repetitions < 1 || workers < 1 || workers > MaxWorkers {
		t.Fatal("invalid diagnostic entries, repetitions, or worker count")
	}
	for range repetitions {
		trace.WithRegion(t.Context(), "scan-diagnostics", func() {
			s, err := Run(t.Context(), root, Options{Workers: workers})
			must(t, err)
			entry, ok := s.Index.Entry(store.Root)
			if !ok || entry.Partial || s.Index.Len() != entries || s.Issues != 0 || s.SkippedMounts != 0 {
				t.Fatalf("incomplete fixture: %d entries, %d issues, %d skipped mounts", s.Index.Len(), s.Issues, s.SkippedMounts)
			}
		})
	}
}

var diagnosticObservation = errors.New("synthetic observation result")

//go:noinline
func diagnosticOpenChild(int, string) (linuxfs.Node, error) {
	return linuxfs.Node{}, diagnosticObservation
}

// BenchmarkObservationDispatch isolates dispatch, joining and slot recycling.
// It performs neither filesystem operations nor index admission.
func BenchmarkObservationDispatch(b *testing.B) {
	var names [4096]string
	for i := range names {
		names[i] = fmt.Sprintf("leaf-%04d", i)
	}
	for _, workers := range []int{1, 2, 16} {
		b.Run(strconv.Itoa(workers), func(b *testing.B) {
			if workers == 1 {
				for b.Loop() {
					for _, name := range names {
						if _, err := diagnosticOpenChild(0, name); err != diagnosticObservation {
							b.Fatal(err)
						}
					}
				}
			} else {
				pool := newObservationPool(b.Context(), workers, diagnosticOpenChild)
				defer pool.close()
				var slots [maxObservations]*observation
				for b.Loop() {
					for remaining := names[:]; len(remaining) != 0; {
						results := pool.observe(0, remaining, slots[:0])
						for _, result := range results {
							if result.err != diagnosticObservation {
								b.Fatal(result.err)
							}
							pool.release(result)
						}
						remaining = remaining[len(results):]
					}
				}
			}
			b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N*len(names)), "ns/entry")
		})
	}
}
