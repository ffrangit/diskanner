package app

import (
	"os"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/ffrangit/diskanner/internal/scan"
	"github.com/ffrangit/diskanner/internal/store"
)

// TestLiveReaderDiagnostics compares live scans with the same index mode.
// The optional reader requests an exact uncached Name window every 250 ms.
func TestLiveReaderDiagnostics(t *testing.T) {
	root := os.Getenv("DISKANNER_SCAN_DIAG_ROOT")
	if root == "" {
		t.Skip("set DISKANNER_SCAN_DIAG_ROOT to a prepared flat fixture")
	}
	entries, err := strconv.Atoi(os.Getenv("DISKANNER_SCAN_DIAG_ENTRIES"))
	must(t, err)
	workers, err := strconv.Atoi(os.Getenv("DISKANNER_SCAN_WORKERS"))
	must(t, err)
	reader := os.Getenv("DISKANNER_DIAG_READER")
	if entries < 2 || workers < 1 || workers > scan.MaxWorkers || (reader != "idle" && reader != "cold") {
		t.Fatal("invalid diagnostic entries, worker count or reader mode")
	}
	session := NewSession(t.Context(), scan.Options{Workers: workers})
	job := session.Start(Target{Path: root})
	done := make(chan Finished, 1)
	start := time.Now()
	go func() { done <- job.Run() }()

	var ticker <-chan time.Time
	if reader == "cold" {
		timer := time.NewTicker(250 * time.Millisecond)
		defer timer.Stop()
		ticker = timer.C
	}
	var durations []time.Duration
	var finish Finished
read:
	for {
		select {
		case finish = <-done:
			break read
		case <-ticker:
			readAt := time.Now()
			list := job.List(t.Context(), Query{Directory: store.Root, Order: Name, Prefix: 128, Refresh: true})
			if list != nil && list.Entries > 1 {
				if list.Len() != list.Entries-1 || list.Available() != min(list.Len(), 128) {
					t.Fatal("inconsistent viewport at an observed revision")
				}
				durations = append(durations, time.Since(readAt))
			}
		}
	}
	elapsed := time.Since(start)
	if finish.Status != Complete || finish.Err != nil {
		t.Fatal(finish)
	}
	session.Finish(finish)
	list := job.List(t.Context(), Query{Directory: store.Root, Order: Name, Prefix: 128, Refresh: true})
	if list == nil || list.Entries != entries || list.Len() != entries-1 || list.Issues != 0 || list.Skipped != 0 {
		t.Fatal("unexpected final fixture")
	}
	if reader == "cold" && len(durations) == 0 {
		t.Fatal("scan ended before the reader sampled it")
	}
	var sum, longest time.Duration
	for _, duration := range durations {
		sum += duration
	}
	if len(durations) > 0 {
		longest = slices.Max(durations)
	}
	t.Logf("workers=%d reader=%s wall=%s queries=%d query_sum=%s query_max=%s", workers, reader, elapsed, len(durations), sum, longest)
}
