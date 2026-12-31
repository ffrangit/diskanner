# Verification and sequential baseline

## Correctness

Run from the repository root as an unprivileged user. The integration suite creates its own temporary files and directories. GNU coreutils supplies an independent reference. A real same-device mount test runs when the host exposes a suitable separate mount at /tmp; no test creates a mount.

```sh
go test -count=1 -cover ./...
go test -race -shuffle=on ./...
go vet ./...
go mod verify
govulncheck ./...
GOTOOLCHAIN=go1.25.6 go test ./...
```

The minimum toolchain check runs on Go 1.25.6, which includes the Linux directory enumeration fix. To verify the lower boundary, run `GOTOOLCHAIN=go1.25.5 go test ./...`. With that version installed or downloadable, the command must fail with `go.mod requires go >= 1.25.6` before running tests.

The tests compare inode metadata, per-directory contributions and aggregate sizes. They cover sparse files, hard links in competing branches, contributions at the budget boundary, symlink loops and broken links, FIFO metadata, inaccessible directories, partial trees, descriptor release, directory replacement, missing metrics, overflow, index pagination and repeated finalization. Deterministic fault injection covers disappearances, stale entries, cancellation in traversal and unavailable mount identity. CLI tests exercise closed output pipes, quoted argument diagnostics and both interrupt stages in subprocesses.

GNU du 9.12 on the recorded host excludes directory lengths from apparent size. Diskanner includes each directory's reported logical size. The integration test probes the local du convention on an empty directory and uses independent directory stat observations to reconcile the totals. The allocated-byte comparison uses the raw GNU du result.

## Timed workloads

Each timed iteration creates a fresh session and performs the entire traversal, accounting and index finalization. A priming scan precedes timing. Fixture generation, the prime and cleanup are excluded. These are warm filesystem-cache measurements. Directory and file names and creation order are deterministic. The benchmark checks the expected entry count and complete coverage on every scan.

| Workload | Construction | Observed entries |
| --- | --- | ---: |
| Wide4096 | One directory with 4,096 empty regular files | 4,097 |
| Tree64x64 | 64 directories with 64 empty files each | 4,161 |
| Depth96 | A chain of 96 empty directories under the root | 97 |
| Links4096 | One seven-byte file with 4,096 additional names | 4,098 |
| Million | 1,000 directories with 1,000 empty files each | 1,001,001 |

Set `TMPDIR` to a writable directory on the filesystem being evaluated. For comparisons, use the same temporary parent directory, toolchain and `GOMAXPROCS`, and run the benchmarks serially. The opt-in Million workload requires more than one million free inodes. The scanner itself never creates fixtures.

```sh
GOMAXPROCS=1 go test ./internal/scan -run '^$' \
  -bench '^BenchmarkScan/(Wide4096|Tree64x64|Depth96|Links4096)$' \
  -benchmem -benchtime=250ms -count=10

DISKANNER_BENCH_MILLION=1 GOMAXPROCS=1 go test ./internal/scan -run '^$' \
  -bench '^BenchmarkScan/Million$' -benchmem -benchtime=3x -count=1
```

## Initial measurement before the phase 1 audit fixes

Recorded on 2026-12-31 in an unprivileged Arch Linux WSL 2 session, kernel 6.18.58.1-microsoft-standard-WSL2, linux/amd64, AMD Ryzen 7 7445HS, 12 logical CPUs visible and 3.5 GiB RAM. The temporary directory was on ext4. The compiler reported go1.27.5-X:nodwarf5. The process used GOMAXPROCS=1, one sequential scanner and the default 256 MiB logical index budget.

The table gives medians of ten benchmark results, with the full observed throughput range. Throughput counts the root and directories. B/op measures cumulative Go heap allocation per scan; index B/entry is the logical budget charged for retained data and allowances. Fixture root name length can affect these counters slightly.

| Workload | ms/scan | Entries/s | Entries/s range | B/op | Allocs/op | Index B/entry |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| Wide4096 | 41.69 | 98,278 | 93,033–102,147 | 647,704 | 12,592 | 97.99 |
| Tree64x64 | 43.78 | 95,043 | 91,478–102,556 | 655,065 | 13,239 | 96.56 |
| Depth96 | 2.90 | 33,458 | 31,986–34,181 | 27,724 | 682 | 117.80 |
| Links4096 | 42.06 | 97,441 | 92,985–101,543 | 1,827,329 | 28,980 | 97.99 |

In this initial measurement, the hard-link workload allocated more transient memory per scan than the wide directory. Profiling during the audit traced much of the difference to construction of full paths during owner selection.

### Million-file run

With one million empty files in 1,000 directories, the scan retained all **1,001,001 entries** under the default budget. One benchmark run of three timed scans reported **11.464 s/scan**, **87,314 entries/s**, **95.26 index B/entry**, **156,168,301 B/op** and **3,078,918 allocations/op**. This is the mean of three iterations reported by Go, separate from the ten-run medians above.

The peak RSS of the isolated benchmark executable across fixture creation, priming, timed iterations and cleanup was **192,528 KiB (188.0 MiB)**. This is a process high-water mark across multiple scans and GC cycles. To reproduce its scope on Linux, compile the test binary and collect the child process's maximum RSS with a resource monitor. The original run used Python's resource.getrusage(RUSAGE_CHILDREN) in a fresh parent that ran only the test binary. The following commands use GNU time for the same Linux counter.

```sh
go test -c ./internal/scan -o /tmp/diskanner-scan.test
DISKANNER_BENCH_MILLION=1 GOMAXPROCS=1 /usr/bin/time -v /tmp/diskanner-scan.test \
  -test.run='^$' -test.bench='^BenchmarkScan/Million$' -test.benchtime=3x -test.benchmem
```

For CPU or heap diagnostics, rerun one workload with Go's -cpuprofile or -memprofile flags and inspect the result using go tool pprof. Process-level profiles also see fixture setup and cleanup; benchmark timing excludes both.

## Measurements after the phase 1 audit fixes

Hard-link owner selection now compares basenames directly when entries share a parent. In ten measurements per version on the same ext4 filesystem, median allocation for Links4096 fell from 2,613,936 to 647,784 B/op, with the longer temporary paths used for that comparison.

The corrected Million run retained all 1,001,001 entries at 95.26 index B/entry and averaged 11.07 s/scan over three timed iterations. Its process peak RSS was 174.3 MiB. Repeating the unchanged audit executable produced 10.86 s/scan, compared with 19.38 s/scan during the audit. The available measurements establish run-to-run variability and do not isolate its cause.

Measurements on native Linux, Windows-backed WSL storage and cold-cache datasets remain pending. The minimum Go version and its module constraint were verified. The host did not expose a FUSE volume for an integration test of zero-inode directory entries.
