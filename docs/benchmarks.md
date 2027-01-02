# Verification and sequential baseline

## Correctness

Run from the repository root as an unprivileged user. The integration suite creates its own temporary files and directories. GNU coreutils supplies an independent reference. A real same-device mount test runs when the host exposes a suitable separate mount at /tmp; no test creates a mount.

```sh
go test -count=1 -cover ./...
go test -race -shuffle=on ./...
go vet ./...
go mod verify
govulncheck ./...
GOTOOLCHAIN=go1.26.0 go test ./...
```

The integrated minimum toolchain check runs on Go 1.26.0, which includes the Linux directory enumeration fix. The scan test still guards the lower bound of Go 1.25.6 required for correct Linux enumeration. The phase 2 terminal dependencies set the higher module minimum.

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

## Phase 2 regression check

A comparison alternated four runs per binary on the same ext4 tree of 250,251 entries within WSL 2. The phase 1 summary binary and the phase 2 scanner with the existing summary command produced identical output. The respective medians were 1.88 and 1.92 s with overlapping ranges. An experimental combined binary that also linked the terminal packages had a 2.11 s median. The application uses separate commands so the summary keeps its smaller dependency graph. A final paired retest produced identical output again, with medians of 1.81 s for phase 1 and 1.83 s for the separate phase 2 summary binary.

The Million workload retained all 1,001,001 entries and used 95.26 index B/entry. One run averaged 20.92 s and allocated 156,166,824 heap bytes per operation. Earlier runs on the same host exhibited large timing variation. This single result does not establish a change in scanner throughput.

## Phase 2 audit corrections

The interactive retest used WSL 2 on ext4, a 120×28 pseudoterminal, and two serial runs per fixture. During scanning, it timed from a key write to a populated terminal frame and checked the selected entry's displayed size against filesystem metadata. A separate flat-directory run retained size ordering and used a sparse file and an allocated file to confirm different leaders under the two metrics.

| Fixture | Selection p95 | Metric switch p95 | Peak process RSS |
| --- | ---: | ---: | ---: |
| 1,001,001 entries in a branched tree | 10.6 ms | 10.3 ms | 137.9–141.0 MiB |
| 1,000,001 entries in a flat directory | 9.0 ms | 10.2 ms | 277.2–297.0 MiB |
| Flat directory with a 64 MiB logical index budget | 9.1 ms | 15.2 ms | 192.8–204.7 MiB |

The 64 MiB runs retained 697,216 observations including the root. The logical index budget excludes query storage and runtime overhead.

Use an existing fixture to measure the costs separately. The command below builds a fresh directory projection for each Snapshot iteration. It reports the logical index reservation, the retained query structures, and cumulative allocations per operation. MetricSwitch uses an already constructed projection.

```sh
DISKANNER_LIST_FIXTURE=/path/to/fixture GOMAXPROCS=1 go test ./internal/app \
  -run '^$' -bench '^BenchmarkWideListing$' -benchmem -benchtime=3x
```

Set `DISKANNER_LIST_BUDGET=67108864` for the partial fixture. A fresh flat projection with one million children retained 61.1 MiB of query structures and allocated 64.9 MiB per construction in the measured run. Constructing a new large list, applying a new sort or filter, and switching an already available metric are distinct operations.

## Reproducing the interactive measurements

Use an interactive Linux or WSL 2 environment with a functioning PTY, procfs,
Go 1.26.0 or newer, and Python 3.10 or newer. The tested filesystem was WSL 2
ext4. Check free inodes with `df -i` before creating two million empty files.
Run from the repository root. Use a short temporary path so the complete root
fits in the terminal frame. Keep benchmarks serial and record the filesystem,
kernel, CPU and Go version with the results.

```sh
work=$(mktemp -d /tmp/diskanner-bench.XXXXXXXX)
python3 -m venv "$work/venv"
"$work/venv/bin/python" -m pip install -r benchmarks/tui/requirements.txt
"$work/venv/bin/python" -m unittest discover -s benchmarks/tui
go build -o "$work/diskanner-tui" ./cmd/diskanner-tui
go version
uname -sr
df -T "$work"
python3 benchmarks/tui/fixtures.py create "$work"

measure() {
  label=$1
  shift
  "$work/venv/bin/python" benchmarks/tui/measure.py \
    --binary "$work/diskanner-tui" --output "$work/$label.json" "$@"
}
for run in 1 2; do
  measure "tree-$run" --root "$work/million"
  measure "flat-$run" --root "$work/nested/wide"
  measure "budget-$run" --root "$work/nested/wide" --budget 67108864
done
python3 benchmarks/tui/fixtures.py markers "$work"
for run in $(seq 1 10); do
  threshold=400000
  if test "$run" -ge 9; then threshold=900000; fi
  measure "nested-active-$run" --root "$work/nested" --markers "$work/markers.json" \
    --phase active --min-active-entries "$threshold" --deep windows --window-samples 4
  measure "nested-complete-$run" --root "$work/nested" --markers "$work/markers.json" \
    --phase complete --deep windows --window-samples 4
done
```

The controller decodes a 120×28 xterm PTY and measures from the key write to
the arrival of the first frame that agrees with the fixture. For each frame,
the expected listing applies the requested order, metric, search, and filter
to the fixture entries. The controller compares the listing total, absolute
selected rank, and every consecutive row in the viewport, including its IEC
size. It checks the Inspector's selected name and exact contributions for
both metrics against the fixture. A budget stop reserves a viewport line for
its reason. Completed scans must report the full fixture count. For a partial
flat scan, the fixture's fixed name length and the reference 64-bit Linux
index accounting give the exact number of entries that fit the budget.

During a scan, the displayed global count identifies an accepted prefix of
the filesystem traversal. The controller checks that this count is within
the fixture and budget bounds, has not gone backward, and agrees with the
displayed logical index reservation. That reservation is rounded to IEC
units, so it cannot distinguish every pair of neighboring revisions. The
expected child count and visible rows come from the prefix and the requested
query. Flat and branched runs read the relevant directory order before launch.
Nested runs use the ext4 enumeration sidecar produced by `fixtures.py markers`
outside the scan root. Keep fixtures unchanged during measurements. Preparing
the reference data reads fixture metadata before the measured keys.

The controller verifies the requested selection or page movement against the
fixture. An action can use a revision between the last verified frame and the
newly drawn frame. The controller accepts a resulting selection only when its
exact movement was possible within those prefixes. The displayed rows and
Inspector must still agree with the newly drawn frame's prefix.

A cold open is the first visit to the child in a fresh process. In the
completed case the child stays unopened until the scan completes. Warm
openings follow that visit. The parent return and in-place selection and
metric operations are separate samples. A frame that crosses completion has
a separate status pair. A timeout has no latency value and fails the run. The
JSON includes the samples, nearest-rank percentiles, final frame, descriptor
and RSS samples. With ten independent cold opens per state, the nearest-rank
p95 is the maximum observed. Four window cycles per process exercise both
edges, adjacent page moves, crossing the retained window, and metric changes
with a distant anchor.

The seventh Page Up or Page Down in each cycle crosses the nominal
128-rank edge window at this terminal size. During active scanning,
new revisions can change the absolute ranks and the moment a query is
needed.

The `Index` numbers are logical reservations, and the RSS is Linux
`VmHWM` for the TUI process. The Go microbenchmarks below report retained
projection and cache estimates and cumulative Go allocations per operation.
The cache estimate counts the visible projection when it is retained in the
cache, so those two estimates should not be added. An active query and any
scratch space can coexist with the cache. The microbenchmarks prepare one
completed scan before timing queries against the index.

```sh
DISKANNER_LIST_FIXTURE="$work/million" GOMAXPROCS=1 go test ./internal/app \
  -run '^$' -bench '^Benchmark(WideListing|DirectoryOpening)$' -benchmem -benchtime=3x
DISKANNER_LIST_FIXTURE="$work/nested/wide" GOMAXPROCS=1 go test ./internal/app \
  -run '^$' -bench '^Benchmark(WideListing|DirectoryOpening)$' -benchmem -benchtime=3x
DISKANNER_LIST_FIXTURE="$work/nested/wide" DISKANNER_LIST_BUDGET=67108864 \
  GOMAXPROCS=1 go test ./internal/app -run '^$' \
  -bench '^Benchmark(WideListing|DirectoryOpening)$' -benchmem -benchtime=3x
DISKANNER_LIST_FIXTURE="$work/nested" DISKANNER_LIST_CHILD=wide GOMAXPROCS=1 \
  go test ./internal/app -run '^$' -bench '^BenchmarkDirectoryOpening$' -benchmem -benchtime=5x
```

The Issues window benchmark uses synthetic in-memory indexes with the same
800 issues and 128-row tail in both sizes. It measures how allocation changes
as the number of visited entries grows without adding retained rows.

```sh
GOMAXPROCS=1 go test ./internal/app -run '^$' -bench '^BenchmarkIssueWindow$' -benchmem -benchtime=5x
```

To compare the summary CLI with the published sequential baseline, build both
versions with the same Go toolchain and run them serially on the same
fixtures. The CLI output and exit status should agree, including for the
budget-limited run. Repeat the measurements in alternating order and record
the full range alongside the medians.

```sh
mkdir "$work/phase1"
git archive 2613061 | tar -x -C "$work/phase1"
go -C "$work/phase1" build -buildvcs=false -o "$work/diskanner-phase1" ./cmd/diskanner
go build -buildvcs=false -o "$work/diskanner" ./cmd/diskanner
for exe in diskanner-phase1 diskanner diskanner diskanner-phase1; do
  GOMAXPROCS=1 /usr/bin/time -f '%e s, %M KiB' "$work/$exe" "$work/million" > "$work/$exe.txt"
done
diff -u "$work/diskanner-phase1.txt" "$work/diskanner.txt"
for exe in diskanner-phase1 diskanner; do
  status=0
  GOMAXPROCS=1 "$work/$exe" -index-budget 67108864 "$work/nested/wide" \
    > "$work/$exe.partial" 2> "$work/$exe.partial.stderr" || status=$?
  test "$status" -eq 1 || exit 1
done
diff -u "$work/diskanner-phase1.partial" "$work/diskanner.partial"
diff -u "$work/diskanner-phase1.partial.stderr" "$work/diskanner.partial.stderr"
```

Record the JSON and benchmark output outside the repository. Run the fixtures
on the filesystem of interest, since the inode order, directory sizes and
timings vary by filesystem. The tested warm directory path only reuses
validated projections from navigation already measured in the same run.
Access outside a retained window incurs another exact index pass when
the cache cannot serve it. The benchmark charges that pass to the input
that requested it. Finishing a scan and releasing a terminal stalled in
the kernel still depend on the underlying OS operations.

### Recheck after the second audit

The first-page retest used WSL 2 ext4, Linux 6.18.58.1, an AMD Ryzen 7
7445HS and Go 1.27.5. There were two serial runs per selection fixture. The
ranges below are the two measured p95 values during scanning and the two
peak RSS readings across the complete processes.

| Fixture | Selection p95 | Metric p95 | Logical index | Peak process RSS |
| --- | ---: | ---: | ---: | ---: |
| Branched, 1,001,001 entries | 5.8–7.9 ms | 7.4–17.4 ms | 90.9 MiB | 140.3–144.6 MiB |
| Flat, 1,000,001 entries | 9.7–11.6 ms | 13.9–16.3 ms | 91.8 MiB | 134.0–148.9 MiB |
| Flat, budget 64 MiB, 697,216 entries | 5.5–7.6 ms | 8.3–15.4 ms | 64.0 MiB | 94.2–99.8 MiB |

In the nested fixture, three first visits after at least 400,000 accepted
entries had a p95 of 26.2 ms. An additional cold first visit with 909,054
accepted entries took 72.2 ms. Four completed-scan cold visits had a maximum
of 73.8 ms. The earlier audit measured a 2,035 ms active-scan p95 for
sequential openings and 2,538 ms after completion. Those openings rebuilt the
listing on every visit. The new warm measurements validate the current
revision before presenting the cached projection. A warm open crossing scan
completion took 40.6 ms in the late-scan run and was recorded separately.

The flat query microbenchmark retained 58,992 bytes for the ordered prefix
and allocated 126,848 bytes per cold query. The full snapshot retained
64,033,848 bytes and allocated 68,060,880 bytes per operation. In the nested
case the parent and child together used 116,975 estimated cache bytes. A
validated cache hit for the child took 10.9 µs in the query microbenchmark
and allocated 11,624 bytes per operation.

Before exact rank windows, the completed-scan deep probes measured
3,843 ms for End and 3,295 ms for preserving an entry whose rank fell
outside the retained window after a metric switch. These are historical
single observations of the full-sort path.

The separate summary executables from phase 1 and the current worktree
produced byte-identical stdout and stderr and identical exit statuses on
the branched, flat and budget-limited fixtures. The branched timed medians
were 6.675 s and 6.584 s. Flat timings varied from 10.694 to 21.980 s in the
published build and 7.425 to 11.610 s in the current build across two paired
orders. These runs do not isolate a cause for the variation. The repeated
Depth96 comparison gave medians of 2.545 ms and 2.560 ms with overlapping
ranges after the initial comparison showed a larger difference.

### Exact rank windows

On WSL 2 ext4, 20 independent nested-fixture scans produced ten cold
openings during scanning and ten after completion. Two active cold
openings were issued above 900,000 accepted entries. The navigation timing
includes reading the window and drawing the verified frame.

| Operation | Scanning p95 | Complete p95 |
| --- | ---: | ---: |
| Cold open | 27.3 ms | 42.9 ms |
| Reopen | 19.9 ms | 19.4 ms |
| Return to parent | 19.3 ms | 19.0 ms |
| Home across a window | 30.6 ms | 38.2 ms |
| End | 34.5 ms | 38.3 ms |
| Page Up across the edge window | 30.4 ms | 38.3 ms |
| Page Down across the edge window | 35.0 ms | 38.9 ms |
| Metric change with the selected ID outside the window | 34.7 ms | 39.4 ms |

The matrix recorded 34 End actions and 32 distant metric switches
entirely during scanning. It recorded 40 End actions and 42 distant metric
switches after completion. An additional late-scanning confirmation took
27.6 ms for the cold open, 32.2 ms for End and 40.5 ms for the metric
switch that crossed into completion.

The repeated root workloads stayed within the latency target. The
branched tree measured 6.9–8.7 ms for selection and 10.9–16.0 ms for
metric switching at 133.3–134.0 MiB peak RSS. The flat workload measured
10.2–11.5 ms and 13.7–17.1 ms at 138.8–141.8 MiB. The 64 MiB case
retained 697,216 entries and measured 6.4–7.7 ms and 11.1–15.3 ms at
96.5–100.0 MiB. Each range represents two serial runs.

The branched fixture uses seven digits in each leaf name. A run with the
previous executable against that same fixture also reported a 91.9 MiB
logical index. The earlier 90.9 MiB figure used six-digit names. The
accounting model charges the name bytes.

The query-only nested benchmark retained 59,035 bytes for the tail and
58,495 bytes for a centered window without prior reuse. The respective
cumulative allocation costs were 126,928 and 91,257 B/op. The separate
full projection measured in the previous round retained about 61 MiB.
The full TUI process, including scanning and all nested navigation, had
peak RSS of 134.5–150.3 MiB over the active-scan runs and 139.5–142.3 MiB
over the completed-scan runs.

### Final audit fixes

On the same WSL 2 host, the synthetic Issues tail over one million files
took 9.6 ms/op and allocated 79,880 B/op in 8 allocations. The third audit's
equivalent run took 313.5 ms/op and allocated 96,079,976 B/op in 1,000,009
allocations. Both retained an estimated 58,432 bytes for the projection.
The 10,000-file retest also used 79,880 B/op in 8 allocations.

With the stricter frame checks, ten cold opens per state had a p95 of
35.9 ms during scanning and 35.3 ms after completion. End took 38.9 ms
and 39.5 ms at p95, and changing metric with an anchor outside the
retained window took 38.0 ms and 42.9 ms. The nested runs peaked at
136.2–146.8 MiB RSS during active runs and 140.9–144.5 MiB after
completion. The query microbenchmark still estimated 117,021 bytes
retained for the parent and child projections in the cache.

Two runs for each root fixture stayed below 100 ms p95 for both selection
and metric changes within the same scan state. A single metric change on
the branched fixture crossed from Scanning to Complete and took 239.5 ms.
That sample belongs to the separate completion-transition group.

### Independent frame validation recheck

The closing recheck used WSL 2 ext4 and Go 1.27.5. Two runs of each root
workload and four nested runs verified 2,680 samples without a timeout. The
active cold openings started at 402,576 and 906,304 accepted entries. The
late run verified a Page Up that crossed into completion, and two root
selection samples crossed into completion. The highest per-run p95 for an
unchanged scan state was 83.1 ms. Peak process RSS was 96.1–151.8 MiB.

`govulncheck ./...` could not fetch its database because the environment
could not resolve `vuln.go.dev`. Vulnerability verification remains pending.

## Phase 3 sequential reference

Build the summary command from `8a3f0b9` and the candidate with the same Go
toolchain. Reuse fixed, unmarked fixtures from `benchmarks/tui/fixtures.py`.
Run the comparisons serially on the same filesystem. The controller primes
each binary, alternates their order per pair, and records one Linux process
RSS high-water mark per scan. It checks the fixture's expected entry count,
coverage and issue counts, then requires byte-identical stdout and stderr
and the same exit status on every run. Report independent filesystem
correctness checks separately from this comparison.

```sh
work=$(mktemp -d /tmp/diskanner-scan.XXXXXXXX)
mkdir "$work/base"
git archive 8a3f0b9 | tar -x -C "$work/base"
go -C "$work/base" build -buildvcs=false -o "$work/baseline" ./cmd/diskanner
go build -buildvcs=false -o "$work/candidate" ./cmd/diskanner
python3 benchmarks/tui/fixtures.py create "$work"

compare() {
  GOMAXPROCS=1 python3 benchmarks/scan/compare.py \
    --baseline "$work/baseline" --candidate "$work/candidate" --pairs 10 "$@"
}
compare --root "$work/million" --entries 1001001 > "$work/tree.json"
compare --root "$work/nested/wide" --entries 1000001 > "$work/flat.json"
compare --root "$work/nested/wide" --entries 697216 \
  --budget 67108864 --budget-stop > "$work/budget.json"
```

The budget case uses the 64-bit reference layout. The root pathname also
contributes to index bytes. Use a short temporary root and check the exact
expected prefix when comparing on a different fixture or build.

The small sequential reference used `8a3f0b9`, WSL 2 ext4, Linux
6.18.58.1, an AMD Ryzen 7 7445HS, Go 1.27.5 and `GOMAXPROCS=1`. Each of
ten Go benchmark samples averaged five scans after fixture setup and
priming. These warm-cache measurements include finalization.

| Workload | Median ms/scan | Range ms/scan | Median B/op | Allocations/op |
| --- | ---: | ---: | ---: | ---: |
| Wide4096 | 26.147 | 24.947–28.977 | 647,868 | 12,595 |
| Tree64x64 | 26.656 | 24.909–27.686 | 655,232 | 13,242 |
| Depth96 | 1.626 | 1.417–1.895 | 27,886 | 685 |
| Links4096 | 23.859 | 22.727–25.742 | 648,102 | 12,600 |

```sh
GOMAXPROCS=1 go -C "$work/base" test ./internal/scan -run '^$' \
  -bench '^BenchmarkScan/(Wide4096|Tree64x64|Depth96|Links4096)$' \
  -benchmem -benchtime=5x -count=10
```

A separate CPU profile of the warm `Wide4096` reference had 5.06 seconds
of samples, including fixture setup and priming. The Linux syscall frame
accounted for 88.9% of flat samples. Cumulative samples included 44.9% in
`openat2`, 18.6% in `statx`, 18.8% in `close`, and 5.9% in `getdents`.
The profile locates CPU cost on this workload. Blocked I/O time and
live-reader contention require separate measurements.

Ten alternating pairs of the small benchmarks compared the standalone
admission refactor with `8a3f0b9`. The reference and refactor medians were
29.199 and 27.474 ms for Wide4096, 29.362 and 29.861 ms for Tree64x64,
2.181 and 1.700 ms for Depth96, and 26.490 and 26.805 ms for Links4096.
The largest increase was 1.7%. Allocation counts matched for all four
workloads.

The synchronized fallback build matched the reference summary byte for
byte on the large branched, flat, and 64 MiB budget fixtures. The budget
run retained 697,216 entries with partial coverage. The following two-pair
pilot used the same warm WSL 2 ext4 fixtures. Peak RSS is the maximum per
process in the measured samples.

| Workload | Baseline median | Candidate median | Baseline peak RSS | Candidate peak RSS |
| --- | ---: | ---: | ---: | ---: |
| Branched | 14.519 s | 17.065 s | 115.5 MiB | 113.8 MiB |
| Flat | 9.231 s | 6.822 s | 117.3 MiB | 118.0 MiB |
| Flat, 64 MiB | 4.592 s | 4.483 s | 81.9 MiB | 81.5 MiB |

One PTY run per binary on the branched fixture verified 387 and 233
actions, respectively, without a timeout. Within one scan state, the
highest per-action p95 was 14.3 ms for the reference and 16.6 ms for the
candidate. The separate completion transitions took 56.9 ms and 9.0 ms.
With a soft descriptor limit of 24, both summary binaries returned the
same partial result for Depth96, with 20 accepted entries and one issue.

The ten paired Go runs of the fallback build put the Tree64x64 and
Depth96 medians 5.5% and 6.4% above their paired reference runs, with
overlapping ranges. To check fixture and scheduling noise, the CLI
replayed one immutable fixture per shape with affinity fixed to one CPU.
Over twenty pairs per shape, Tree64x64 went from 33.799 to 34.612 ms and
Depth96 from 24.053 to 24.120 ms, including process startup. The
same-binary controls showed overlapping ranges and a 6.4% median
difference on Depth96. These short CLI runs and the Go microbenchmarks
measure different boundaries.

Four additional pairs on the same million-entry branched fixture used
CPU affinity fixed to CPU 2. The reference median was 7.403 s (range
6.430–9.418 s), and the fallback build median was 6.847 s (range
6.525–7.344 s). The spread between the pilot and the controlled runs
limits the conclusions to this environment. Cold caches, native Linux,
and Windows-backed WSL mounts remain unmeasured for this stage.

With network access to `vuln.go.dev`, `govulncheck ./...` completed for
this stage and reported no vulnerabilities.

## Within-directory observation pool

Use `-scan-workers N` in both Diskanner commands. One worker follows the
sequential path. Keep binaries, fixtures, CPU affinity and `GOMAXPROCS`
fixed for the comparison. The Linux summary controller alternates the
order inside each pair and checks complete output and exit-status parity.
The PTY controller independently verifies each rendered frame. It samples
process descriptors approximately every 20 ms during output handling and
reports the largest sampled count.

```sh
go build -buildvcs=false -o "$work/pool" ./cmd/diskanner
go build -buildvcs=false -o "$work/pool-tui" ./cmd/diskanner-tui
for workers in 2 4 8 16; do
  GOMAXPROCS=4 taskset -c 2-5 python3 benchmarks/scan/compare.py \
    --baseline "$work/pool" --candidate "$work/pool" \
    --baseline-workers 1 --candidate-workers "$workers" \
    --root "$work/nested/wide" --entries 1000001 --pairs 10 \
    > "$work/flat-w$workers.json"
done
DISKANNER_SCAN_WORKERS=4 GOMAXPROCS=4 taskset -c 2-5 go test ./internal/scan \
  -run '^$' -bench '^BenchmarkScan/' -benchmem -benchtime=3x

for workers in 1 2 4 8 16; do
  taskset -c 2-5 "$work/venv/bin/python" benchmarks/tui/measure.py \
    --binary "$work/pool-tui" --root "$work/nested/wide" \
    --scan-workers "$workers" --output "$work/pty-w$workers.json"
  taskset -c 2-5 "$work/venv/bin/python" benchmarks/tui/measure.py \
    --binary "$work/pool-tui" --root "$work/nested/wide" \
    --scan-workers "$workers" --cancel-after 200000 --output "$work/cancel-w$workers.json"
done
```

Adjust the CPU list to the host. Use the unmarked fixtures and the Python
environment from the interactive measurement procedure. The Go benchmark
checks the final root record, counts and logical index reservation against
a sequential prime on the same fixture. Cancellation is measured from the
key write to the first independently verified `Cancelled` frame. The
report includes the observed prefix on both sides of the action, since a
periodic screen refresh can lag the accepted-entry count in the scanner.

### Warm WSL 2 results

The tests ran on ext4 in WSL 2, Linux 6.18.58.1, AMD Ryzen 7 7445HS and
Go 1.27.5. The summary and Go runs used CPUs 2–5 and `GOMAXPROCS=4`.
On a flat fixture with 100,001 entries, the sequential reference at
`175ec6f` and the pool build with one worker took medians of 0.608 s
and 0.607 s over ten pairs. Peak process RSS was 17.6 MiB for both.

Each pool comparison below used ten serial, alternating pairs on that
same fixture. Speedup is the median of the per-pair ratios `one / pool`.
The approximate 95% intervals resample the paired ratios 10,000 times.
Each speedup uses its own paired reference block. The
one-worker medians varied from 0.632 to 1.173 s across the four blocks.

| Workers | Paired reference median | Pool median | Pool entries/s | Paired speedup and interval | Peak RSS |
| ---: | ---: | ---: | ---: | ---: | ---: |
| 2 | 0.632 s | 1.623 s | 61,605 | 0.373× (0.367–0.401) | 17.6 MiB |
| 4 | 1.154 s | 1.735 s | 57,646 | 0.666× (0.640–0.671) | 17.6 MiB |
| 8 | 0.952 s | 1.306 s | 76,569 | 0.729× (0.682–0.835) | 17.6 MiB |
| 16 | 1.173 s | 1.199 s | 83,405 | 0.974× (0.930–1.091) | 17.6 MiB |

The paired median system times rose from 0.529 to 1.694 s at two workers
and from 0.956 to 1.433 s at sixteen. These process counters show higher
system CPU time on this workload. They cannot isolate the source of
kernel, virtual machine, or runtime contention.

The warm Wide4096 Go fixture had the following cumulative allocation
medians across three samples of three scans per setting. The same
benchmark also ran Tree64x64, Depth96 and Links4096 at every setting.

| Workers | Wide4096 B/op | Wide4096 allocations/op |
| ---: | ---: | ---: |
| 1 | 648,058 | 12,596 |
| 2 | 650,002 | 12,622 |
| 4 | 650,936 | 12,627 |
| 8 | 654,538 | 12,640 |
| 16 | 656,792 | 12,660 |

The large-fixture pilots matched the sequential summary byte for byte,
including the partial result of exactly 697,216 entries at 64 MiB. Each
cell shows the paired reference and candidate wall times. The branched
two-worker test used medians from three pairs. The remaining cells used
one pair each, after priming the fixture once per topology.

| Workers | Branched million | Flat million | Flat, 64 MiB |
| ---: | ---: | ---: | ---: |
| 2 | 13.094 → 35.637 s | 10.806 → 30.698 s | 4.351 → 11.370 s |
| 4 | 8.964 → 16.052 s | 6.828 → 17.527 s | 7.719 → 12.412 s |
| 8 | 11.535 → 18.556 s | 6.428 → 10.707 s | 6.984 → 6.322 s |
| 16 | 9.278 → 13.513 s | 11.609 → 8.848 s | 5.575 → 6.272 s |

Peak summary RSS for the pool ranged from 118.6 to 122.2 MiB in the
full-fixture pilots and from 86.1 to 86.9 MiB with the 64 MiB index budget.
The largest per-pair increase in process RSS was 3.0 MiB. The logical
index reservation and the temporary pool have different lifetimes.

Four additional alternating pairs rechecked the flat-million result at
sixteen workers. The sequential and pool medians were 5.006 s
and 6.177 s. Every paired speedup was below one, with a range of
0.787–0.874×. The throughput criteria for selecting a parallel default
were unmet on this host.

The flat-million PTY runs verified 1,420 actions without a timeout.
There were two runs at one worker and one run per other setting. The p95
column is the highest group observed within one scan state. The three
actions crossing into completion took 6.0–36.9 ms. Cancellation was
measured twice per setting after at least 200,000 displayed entries.

| Workers | Highest same-state p95 | Peak sampled descriptors | Peak PTY RSS | Cancel to verified frame |
| ---: | ---: | ---: | ---: | ---: |
| 1 | 16.8 ms | 12 | 134.2 MiB | 18.8–19.2 ms |
| 2 | 15.3 ms | 15 | 135.4 MiB | 19.2–19.6 ms |
| 4 | 4.4 ms | 19 | 138.9 MiB | 24.0–41.2 ms |
| 8 | 9.5 ms | 27 | 137.8 MiB | 19.1–20.8 ms |
| 16 | 14.6 ms | 43 | 129.4 MiB | 19.3–19.7 ms |

The last descriptor sample after every cancellation had ten process
descriptors while the explorer was still open. The cancellation frames
showed coherent prefixes and kept the stop reason visible.

The marked nested fixture verified another 272 actions across two runs
with exact rank windows, one at one worker and one at sixteen. Cold
openings during scanning took 22.9 and 24.0 ms. Both runs checked End,
cross-window Page Up and Page Down, and a metric change with a distant
anchor, without timeouts. The throughput and interaction results apply
to warm WSL 2 ext4. Cold caches, native Linux, HDDs and Windows-backed WSL
mounts remain unmeasured for this pool.

## Observation pool diagnosis at `a07c480`

The reference host was the same WSL 2 ext4 setup described above. The
investigation used Go 1.27.5, CPUs 2–5 and `GOMAXPROCS=4`. The one-P
control used the same affinity. The separate group-annotation runs
used CPUs 8–11. The fixtures were the 100,001-entry flat directory and
Tree64x64 from the preceding baselines. A separate reader experiment
used the flat million-entry fixture. The index budget was 256 MiB.
Runs used warm caches and unchanged fixtures.

### Normal scans

The summary controller primed each variant and alternated within each
pair. Every timed summary matched its sequential reference byte for
byte. CPU times are separate medians of the process user and system
counters. Speedup is the median of the individual `1 / pool` wall-time
ratios, with the observed range. Settings with larger groups and the
two-worker regression were sampled. The earlier worker matrix was
reused for the other settings.

| Fixture and workers | Pairs | Median wall, reference → pool | Median user CPU | Median system CPU | Paired speedup (range) |
| --- | ---: | ---: | ---: | ---: | ---: |
| Flat, 1 → 2 | 6 | 0.594 → 1.525 s | 0.163 → 0.457 s | 0.459 → 1.578 s | 0.383× (0.349–0.426) |
| Flat, 1 → 16 | 6 | 0.569 → 0.706 s | 0.130 → 0.327 s | 0.466 → 0.910 s | 0.819× (0.765–0.827) |
| Tree64x64, 1 → 2 | 8 | 51.7 → 86.2 ms | 9.5 → 32.2 ms | 45.4 → 76.9 ms | 0.605× (0.528–0.621) |
| Flat, 1 → 2, one P | 6 | 1.045 → 1.140 s | 0.292 → 0.341 s | 0.855 → 0.806 s | 0.918× (0.642–0.999) |

Restricting Go to one P shrank the two-worker penalty and the excess
system CPU in the corresponding paired comparison. The one-P control
also changed the sequential baseline. It serializes ordinary Go
execution and can still overlap syscalls. The combination of results
supports a scheduling and synchronization cost without attributing, or
quantifying, a specific kernel contention mechanism.

### CPU and filesystem costs

The CPU profiles contain five flat scans each, without execution
tracing. These are selected stack costs. Inclusive rows may overlap.
CPU samples are accumulated process time and have 10 ms granularity.

| Sampled stack | 1 worker | 2 workers | 16 workers |
| --- | ---: | ---: | ---: |
| Total sampled CPU | 7.49 s | 15.25 s | 7.78 s |
| `openat2` | 4.01 s (54%) | 3.39 s (22%) | 2.48 s (32%) |
| `statx` | 1.41 s (19%) | 1.56 s (10%) | 1.13 s (15%) |
| Child and pinned-node `unix.Close` path | 1.17 s (16%) | 1.15 s (8%) | 0.98 s (13%) |
| `Readdirnames` | 0.54 s (7%) | 0.49 s (3%) | 0.38 s (5%) |
| Runtime `futex`, self | 0.03 s (<1%) | 6.25 s (41%) | 1.67 s (21%) |
| Runtime scheduler `schedule` | 0.02 s (<1%) | 4.95 s (32%) | 1.42 s (18%) |
| Channel send `chansend1` | <0.01 s | 1.89 s (12%) | 0.42 s (5%) |
| Index admission `admission.accept` | 0.05 s (<1%) | 0.24 s (2%) | 0.17 s (2%) |

The sequential path spends most of its CPU at filesystem syscall
stacks. The pool adds observable scheduling and synchronization costs.
At two workers, 5.09 of the 6.25 sampled seconds in `futex` appeared
under `futexwakeup`. This locates a cost in Go runtime wakeups. It
provides no attribution to a kernel filesystem lock. An isolated
no-I/O benchmark using the current dispatch loop measured medians of
8.68 ns/entry for direct calls and 427/442 ns/entry at 2/16 workers
across five repetitions, with zero measured allocations per operation.
An operation covers 4,096 names. The synthetic costs are independent
of the CLI measurements and should be interpreted in their own workload.

The following single-scan traces used the unmodified engine. Each cell
shows syscall count and p50/p95 elapsed microseconds from the Go
syscall-state transitions. The measurement can include scheduling
delays. Counts cover the scanner and pool goroutines inside the test
region. The pool preflight adds a read of `/proc/self/fd`.

| Call | 1 worker | 2 workers | 16 workers |
| --- | ---: | ---: | ---: |
| `openat2` | 100,000 · 3.84/7.74 µs | 100,000 · 4.48/10.43 µs | 100,000 · 3.78/8.32 µs |
| `statx` | 100,001 · 1.98/3.52 µs | 100,001 · 2.24/3.84 µs | 100,001 · 1.92/3.39 µs |
| `close` | 100,002 · 1.92/3.39 µs | 100,003 · 2.11/4.03 µs | 100,003 · 1.73/3.33 µs |
| `getdents64` | 393 · 167/327 µs | 395 · 163/276 µs | 395 · 134/238 µs |
| `openat` | 2 | 3 | 3 |

The summed `openat2` elapsed times were 551/593/464 ms. Peak
simultaneous calls were 1/2/4. A second trace pair in reverse order had
`openat2` p95 of 5.89 → 9.54 µs and sums of 461 → 568 ms.
Both trace pairs show a longer syscall tail at two workers with the
same child call count. The change in elapsed syscall time is much
smaller than the change in coordinator wait. Elapsed syscall times can
overlap and cannot resolve host and guest kernel effects.

### Coordinator, workers and readers

In the same plain traces the coordinator was blocked in the group join
for 1.505 of 2.612 s at two workers (25,000 joins) and 0.513 of 1.055 s
at sixteen (3,125 joins). The worker goroutines spent respectively
2.40 and 10.07 aggregate seconds blocked on receive and 1.58 and 5.87 s
runnable while awaiting execution. The receive figures represent about
46% and 60% of the respective worker-time envelopes, using scan elapsed
time multiplied by worker count. Work counts across workers were
49,993–50,007 at two and 5,990–6,532 at sixteen. Work was distributed
across workers, with substantial time spent outside the observation
calls. Aggregate goroutine time and coordinator wall time have
different denominators.

Separate annotated traces add group size and first-ready events. The
flat fixture used groups of four and 32. With two workers, Tree64x64
used 512 groups of two, 336 of three and 272 of four. Only 3,120 of
4,160 child observations used the pool. With sixteen workers the tree
used 414 groups, only six of which reached 32 names. Result slots held
by the ancestors and directory-batch boundaries both affect group
size. On the flat fixture the first DFS result became ready a median
3.4 µs before the join ended at two workers (p95 66 µs), and 52 µs
before it ended at sixteen (p95 122 µs). This is an opportunity window
for earlier same-directory work. The time overlaps observation,
scheduling and wakeups, and cannot be counted as recoverable wall time.

The reader test used a live index even in the idle control, with one
instrumented run per cell. The cold case used a 128-row exact Name
window every 250 ms, bypassing reuse of the previous projection.
Writer waits appeared in the block profile at `Live.begin`. The same
contention appeared at the reader's `Live.Read` unlock in the mutex
profile. With no reader, both settings had no recorded wait at
`Live.begin`. The summary CLI reproduces the slowdown without the
live index lock.

| Cold reader | Active queries | Total / max query time | Writer wait at `Live.begin` | Writer wait as share of run |
| --- | ---: | ---: | ---: | ---: |
| 1 worker | 78 | 1.345 s / 35.4 ms | 1.338 s | 6.8% |
| 2 workers | 131 | 2.744 s / 66.5 ms | 2.720 s | 8.3% |

The active run wall times were 19.66 and 32.84 s. Idle controls took
42.14 and 37.60 s. The large unpaired variation precludes using those
wall times to estimate reader-induced slowdown or comparing the two
worker counts as an interaction benchmark. The lock profiles show the
writer blocking behind an exact reader on this workload. They do not
measure PTY interaction latency.

### Next experiment and acceptance criteria

1. **Batch dispatch.** High expected impact on handoff cost, low to
   moderate complexity and risk. Keep the existing group, reserve all
   its slots as today, and dispatch contiguous ranges of at most two
   names. Keep at least `min(workers, group size)` independent ranges
   so small groups can still use the available workers. Each worker
   checks cancellation per name, fills that name's existing result
   slot, and signals completion once per range. The
   coordinator joins before admitting in the current DFS order. With no
   additional tasks queued, the flat fixture should generate 50,000
   sends and completion signals instead of 100,000. Check this against
   the current pool in a separate change.
2. **Shorten the group barrier.** The first-ready traces show a
   potential opportunity, especially at sixteen workers. Admit a ready
   leaf prefix only if batching leaves material wait. The stronger
   coupling between admission and in-flight work increases complexity
   and risk. A directory descent still requires explicit handling of
   parent borrowers, pending slots and descriptor pressure. Measure
   slow-first and slow-last results before evaluating this change.
3. **Reduce redundant filesystem work.** The warm flat fixture shows
   one mount-safe open, one pinned metadata read and one close per
   child. There is no demonstrated duplicate leaf call to remove. A
   later experiment could try reusing a safely opened directory for
   enumeration and admission and count whether it saves an extra
   directory open. This has low upside on the flat fixture and a high
   correctness burden under replacement, unreadable directories,
   symlinks and same-device mounts. Earlier release of leaf pins
   targets descriptor lifetime while keeping the same syscall count.
   Keep mount-boundary checks, raw names and pinned identity.
4. **Measure live-index readers separately.** Cold exact windows can
   block the writer. Reader work is independent of the CLI regression
   and the dispatch change. A change to index locking or query
   projection requires paired evidence on active UI workloads.

For a batching prototype, require the expected drop in scheduler
events per name and no per-entry allocation. Run at least ten
alternating pairs on Flat and Tree64x64, comparing identical worker
counts before and after. As experimental gates, target at least 15%
better median throughput for the two-worker flat scan, a paired 95%
interval supporting a gain, and no greater than 3% throughput loss in
the one-worker default or in a secondary workload. Recheck at sixteen
workers and with native Linux before drawing platform-wide conclusions.
A gain over the current pool is a separate result from a gain over the
sequential scanner.

Require exact coverage, deterministic DFS and hard-link ownership,
including full scans and the low-budget prefix. Exercise out-of-order
completion, uneven ranges, saturation, cancellation during a range,
low descriptor limits and `EMFILE` replay, symlink and mount cases,
and mixed filesystem failures. Run race and shuffled tests. Retain
the existing `2 * workers` slot bound, verify descriptor release and
compare peak RSS, allocations and cancellation against the current
pool. Use the verified PTY workloads for both scan states. Preserve
p95 interaction below 100 ms with coherent frames and unchanged
cancellation behavior. One worker remains the default.

### Reproduction

Reuse the fixtures above. `FLAT`, `TREE` and `WIDE` are their absolute
paths (100,000 regular files, Tree64x64, and one million regular files).
Use the existing `benchmarks/tui/fixtures.py create` command to build a
new million-entry fixture when needed. The flat fixture contains
`f0000000` through `f0099999`. Tree64x64 contains `d0000` through
`d0063`, with `f000000` through `f000063` in every directory. Create
empty files in index order on the same filesystem if either fixture
needs to be rebuilt. Use a temporary results directory outside the
repository. These commands use the current diagnostic tests and the
production engine from `a07c480`.

```sh
work=$(mktemp -d)
export GOMAXPROCS=4
go build -buildvcs=false -o "$work/summary" ./cmd/diskanner
go test -c -o "$work/scan.test" ./internal/scan
go test -c -o "$work/app.test" ./internal/app

# Normal runs first, on a quiet host.
for workers in 2 16; do
  taskset -c 2-5 python3 benchmarks/scan/compare.py \
    --baseline "$work/summary" --candidate "$work/summary" \
    --baseline-workers 1 --candidate-workers "$workers" \
    --root "$FLAT" --entries 100001 --pairs 6 > "$work/normal-w$workers.json"
done
taskset -c 2-5 python3 benchmarks/scan/compare.py \
  --baseline "$work/summary" --candidate "$work/summary" --baseline-workers 1 \
  --candidate-workers 2 --root "$TREE" --entries 4161 --pairs 8 > "$work/tree.json"
GOMAXPROCS=1 taskset -c 2-5 python3 benchmarks/scan/compare.py \
  --baseline "$work/summary" --candidate "$work/summary" --baseline-workers 1 \
  --candidate-workers 2 --root "$FLAT" --entries 100001 --pairs 6 > "$work/one-p.json"

# Independent CPU and execution-trace runs.
export DISKANNER_SCAN_DIAG_ROOT="$FLAT" DISKANNER_SCAN_DIAG_ENTRIES=100001
for workers in 1 2 16; do
  export DISKANNER_SCAN_WORKERS="$workers"
  DISKANNER_SCAN_DIAG_REPETITIONS=5 taskset -c 2-5 "$work/scan.test" \
    -test.run='^TestPreparedScanDiagnostics$' -test.cpuprofile="$work/cpu-w$workers.pprof"
  taskset -c 2-5 "$work/scan.test" -test.run='^TestPreparedScanDiagnostics$' \
    -test.trace="$work/w$workers.trace"
  go tool pprof -top -cum -nodefraction=0 "$work/cpu-w$workers.pprof"
  go tool trace -d=parsed "$work/w$workers.trace" | \
    python3 benchmarks/scan/trace_diagnostics.py > "$work/trace-w$workers.json"
  go tool trace -pprof=sync "$work/w$workers.trace" > "$work/sync-w$workers.pprof"
  go tool pprof -top "$work/sync-w$workers.pprof"
done
# To repeat the plain trace control, rerun only the trace at 2 then 1 workers.
taskset -c 2-5 "$work/scan.test" -test.run='^$' \
  -test.bench='^BenchmarkObservationDispatch$' -test.benchtime=350ms \
  -test.count=5 -test.benchmem

# Optional group annotation. The overlay is compiled separately.
overlay=$(python3 benchmarks/scan/trace_diagnostics.py --overlay "$work/overlay")
go test -overlay "$overlay" -c -o "$work/annotated.test" ./internal/scan
for root in "$FLAT" "$TREE"; do
  entries=4161
  [ "$root" != "$FLAT" ] || entries=100001
  for workers in 2 16; do
    DISKANNER_SCAN_DIAG_ROOT="$root" DISKANNER_SCAN_DIAG_ENTRIES="$entries" \
      DISKANNER_SCAN_WORKERS="$workers" taskset -c 8-11 "$work/annotated.test" \
      -test.run='^TestPreparedScanDiagnostics$' -test.trace="$work/group-$entries-w$workers.trace"
    go tool trace -d=parsed "$work/group-$entries-w$workers.trace" | \
      python3 benchmarks/scan/trace_diagnostics.py > "$work/group-$entries-w$workers.json"
  done
done

# Index reader attribution. Keep the profiles separate from normal timing.
export DISKANNER_SCAN_DIAG_ROOT="$WIDE" DISKANNER_SCAN_DIAG_ENTRIES=1000001
for workers in 1 2; do
  for reader in idle cold; do
    out="$work/live-w$workers-$reader"
    DISKANNER_SCAN_WORKERS="$workers" DISKANNER_DIAG_READER="$reader" \
      taskset -c 2-5 "$work/app.test" -test.run='^TestLiveReaderDiagnostics$' -test.v \
      -test.blockprofile="$out-block.pprof" -test.blockprofilerate=1 \
      -test.mutexprofile="$out-mutex.pprof" -test.mutexprofilefraction=1
    go tool pprof -top -cum -nodefraction=0 "$out-block.pprof"
    go tool pprof -top -cum -nodefraction=0 "$out-mutex.pprof"
  done
done
```

The trace analyzer reads the Go 1.27 parsed format and expects exactly
one completed diagnostic scan per trace on a host with `openat2`.
Keep profiling and trace analysis separate from normal runs. The
profiles use the methods described in the [Go profiling
documentation](https://pkg.go.dev/runtime/pprof#hdr-Types_of_profiles).
The study did not have kernel tracing through `strace`, `perf` or eBPF.
It cannot isolate VFS locks, host scheduling or physical I/O, and covers
neither cold caches nor native Linux, HDDs or Windows-backed mounts.

## Two-name observation ranges on WSL 2 ext4

This section records the closed experiment. The range implementation
was reverted in `c5312af`. Use the historical candidate revision
`0ed744f` to reproduce the comparisons below.

The range implementation reserves the same result slots as the
single-name pool at `9862012`. A group of up to `2 * workers` names uses
at most `workers` queued tasks, each holding one or two adjacent names.
If a group has fewer names than workers, each name uses its own range.
The workers check cancellation before every name and report completion
once per range. The coordinator joins the group before admitting
results in DFS order. The descriptor reserve and one-worker default
are the same as the reference.

### Handoffs and paired throughput

The runs used the warm ext4 fixtures and WSL 2 host above,
`GOMAXPROCS=4`, CPUs 2–5 and the default index budget. The summary
controller primed both binaries and checked identical complete
output, including sizes, coverage, issues and skipped mounts, within
each comparison. Every row used twelve alternating pairs. Values in
the speedup column are medians of the per-pair ratios `old / range`,
or `sequential / range` for the last row. The 95% intervals use
10,000 bootstrap resamples of the paired ratios.

| Fixture and comparison | Median wall, reference → range | Entries/s, reference → range | Paired speedup (95% interval) |
| --- | ---: | ---: | ---: |
| Flat, old 2 → range 2 | 2.283 → 1.873 s | 43,804 → 53,402 | 1.207× (1.188–1.238) |
| Flat, old 1 → range 1 | 0.797 → 0.772 s | 125,493 → 129,526 | 1.017× (0.988–1.037) |
| Tree64x64, old 2 → range 2 | 72.4 → 69.8 ms | 57,489 → 59,619 | 1.022× (0.987–1.061) |
| Flat, old 16 → range 16 | 0.726 → 0.760 s | 137,799 → 131,542 | 0.959× (0.937–0.980) |
| Flat, old 16 → range 16, repeat | 0.684 → 0.719 s | 146,223 → 139,146 | 0.965× (0.936–0.969) |
| Flat, sequential → range 2 | 0.595 → 1.604 s | 168,026 → 62,343 | 0.369× (0.348–0.391) |

The flat two-worker gain clears the 15% target. Median process user
CPU fell from 0.721 to 0.565 s and system CPU from 2.281 to 1.874 s
within that comparison. The sequential mode and Tree64x64 met the
3% regression allowance. The flat sixteen-worker configuration
exceeded that allowance in both blocks. Combining the two
sixteen-worker blocks gives a median speedup of 0.9619× with a
95% interval of 0.9434–0.9697, stratifying the bootstrap by block.
The full performance criteria are unmet on this host.

Independent overlay traces confirmed the handoff counts. At two
workers the flat scan still made 100,000 child `openat2` calls in
25,000 groups. Sends and completion signals each fell from 100,000
to 50,000. Tree64x64 had 512 groups of two, 336 of three and 272 of
four. The pool still observed 3,120 of its 4,160 children, and both
handoff counts fell from 3,120 to 2,240. Skip the overlay for normal
timing. The accounting tests additionally compare exact full and
budget-limited indexes, DFS IDs and hard-link ownership against the
sequential engine.

Logical index usage matched the reference at 97.99 B/entry on
Wide4096 and 96.56 B/entry on Tree64x64. On Wide4096 the two-worker
medians changed from 649,997 to 649,949 B/op, and from 12,622 to
12,621 allocations/op. On Tree64x64 they changed from 659,994 to
657,272 B/op, with 13,268 allocations/op in both. Each median is
based on three samples of three scans. These are cumulative Go heap
allocations. The normal summary runs had equal measured peak RSS
within each paired block.

### Terminal verification

The PTY controller verified frame contents during and after each scan.
The p95 shown is the highest across the action and scan-state groups
in each run, including a transition group when observed. The two
fixtures exercised selection, metric changes, opening a wide
directory, and movement across rank windows.

| Fixture | Build and workers | Verified actions | Highest p95 | Peak sampled FDs |
| --- | --- | ---: | ---: | ---: |
| Flat million | Old, 2 | 490 | 21.0 ms | 15 |
| Flat million | Range, 2 | 515 | 10.2 ms | 15 |
| Flat million | Range, 1 | 317 | 10.7 ms | 12 |
| Marked nested million | Old, 2 | 199 | 33.1 ms | 16 |
| Marked nested million | Range, 2 | 199 | 47.7 ms | 16 |

All measurements in the table completed without a frame timeout. The
marked fixture's cold-open samples were 20.8 and 43.7 ms respectively.
In a separate run per build after at least 200,000 displayed entries,
cancellation reached a verified frame in 37.0 and 19.2 ms. Each run
ended at 10 sampled descriptors while the explorer was still open.
Peak process RSS in the two-worker flat PTY runs was 136.6 MiB for
the old pool and 140.0 MiB for ranges. The marked runs recorded
137.0 and 136.7 MiB respectively.
The candidate passed the 100 ms interaction target. Single runs
provide a threshold check with limited samples for some actions.

One earlier cold-open attempt used stale marker metadata beside
files that had returned to zero length. Its timeout was excluded from
the latency comparison after checking the marker sizes and repeating
both builds on the intact marked fixture.

### Reproduction

Use the `FLAT` and `TREE` fixtures defined above. Use separate
temporary directories for raw results and for the baseline export.
Build both binaries and the TUI with the same Go toolchain and
`-buildvcs=false`.

```sh
work=$(mktemp -d)
mkdir "$work/baseline" "$work/range-source"
git archive 9862012 | tar -x -C "$work/baseline"
git archive 0ed744f | tar -x -C "$work/range-source"
export GOMAXPROCS=4
(
  cd "$work/baseline"
  go build -buildvcs=false -o "$work/base" ./cmd/diskanner
  go build -buildvcs=false -o "$work/base-tui" ./cmd/diskanner-tui
)
go -C "$work/range-source" build -buildvcs=false -o "$work/range" ./cmd/diskanner
go -C "$work/range-source" build -buildvcs=false -o "$work/range-tui" ./cmd/diskanner-tui
run_pairs() {
  taskset -c 2-5 python3 benchmarks/scan/compare.py \
    --baseline "$1" --candidate "$work/range" --baseline-workers "$2" \
    --candidate-workers "$3" --root "$4" --entries "$5" --pairs 12 > "$work/$6.json"
}
run_pairs "$work/base" 2 2 "$FLAT" 100001 flat-w2
run_pairs "$work/base" 1 1 "$FLAT" 100001 flat-w1
run_pairs "$work/base" 2 2 "$TREE" 4161 tree-w2
run_pairs "$work/base" 16 16 "$FLAT" 100001 flat-w16
run_pairs "$work/range" 1 2 "$FLAT" 100001 sequential-vs-range
run_pairs "$work/base" 16 16 "$FLAT" 100001 flat-w16-repeat
```

To reproduce an interval, collect `baseline.seconds / candidate.seconds`
for each pair and compute its median. Use a seeded Python
`random.Random(9862012)` and `choices(ratios, k=len(ratios))` to
resample each block 10,000 times. For several blocks, draw within
each block before computing the resample median over all draws.
Sort the medians and take the values at zero-based indices 249 and
9749.

For handoff counts, copy the current `benchmarks/scan/trace_diagnostics.py`
into the temporary baseline export. Follow the group annotation recipe
above from each source directory, using an independent overlay directory
and test binary per revision. The `task_handoffs` field gives the actual
send and completion counts.

Use test binaries built with `go test -c ./internal/scan` in each
source tree for the allocation comparisons. For each binary, run
with workers 1, 2 and 16, setting `DISKANNER_SCAN_WORKERS` and using
`taskset -c 2-5` with
`-test.run='^$' -test.bench='^BenchmarkScan/(Wide4096|Tree64x64)$' -test.benchmem -test.benchtime=3x -test.count=3`.

Use the Python environment from the PTY verification procedure.
`FLAT_MILLION` is the unmarked wide directory and `MARKED` is the
directory containing `markers.json` and `nested/wide` with intact markers.

```sh
DISKANNER_TEST_TUI="$work/range-tui" python3 -m unittest discover -s benchmarks/tui
for build in base range; do
  taskset -c 2-5 python3 benchmarks/tui/measure.py --binary "$work/$build-tui" \
    --root "$FLAT_MILLION" --scan-workers 2 --output "$work/$build-flat-pty.json"
  taskset -c 2-5 python3 benchmarks/tui/measure.py --binary "$work/$build-tui" \
    --root "$MARKED/nested" --markers "$MARKED/markers.json" --scan-workers 2 \
    --phase active --min-active-entries 400000 --deep windows --window-samples 4 \
    --output "$work/$build-nested-pty.json"
  taskset -c 2-5 python3 benchmarks/tui/measure.py --binary "$work/$build-tui" \
    --root "$FLAT_MILLION" --scan-workers 2 --cancel-after 200000 \
    --output "$work/$build-cancel-pty.json"
done
taskset -c 2-5 python3 benchmarks/tui/measure.py --binary "$work/range-tui" \
  --root "$FLAT_MILLION" --scan-workers 1 --output "$work/default-flat-pty.json"
```

The measured speedups apply to warm WSL 2 ext4 on this host. Native
Linux, cold caches, HDDs and Windows-backed mounts remain unmeasured.

## Sequential follow-up after closing the range experiment

The production Go files match `a07c480`. The CLI and the explorer
both default to one worker. Two alternating pairs each compared the
restored CLI with the published CLI. Flat compared the restored
default with one explicit worker on the published build. Tree64x64
used two workers on both. The complete summaries and exit statuses
matched byte for byte. The retained trace overlay also confirmed
3,120 sends and 3,120 completions for 3,120 pooled child observations
on Tree64x64. The existing exact-index and budget-prefix tests covered
the cases that the two summary comparisons did not exercise.

### Where the sequential scanner spends time

The existing CPU profile of five warm flat scans attributed 53.5%
of samples to `openat2`, 18.8% to `statx`, 15.6% to the pinned-node
`close` path, and 7.2% to `Readdirnames` including 5.7% in
`getdents64`. `admission.accept` accounted for 0.67% and
`Index.Finalize` for 0.27%. These are inclusive samples. The profile
uses the summary index and therefore excludes live-reader contention.

The existing flat trace was supplemented with one warm trace each
on Tree64x64 and Depth96, all with one worker. Counts include the
root. The kernel wrapper for opening the root also uses `openat`.

| Fixture | `openat2` | `statx` | `close` | `openat` | `getdents64` |
| --- | ---: | ---: | ---: | ---: | ---: |
| Flat, 100,001 entries | 100,000 | 100,001 | 100,002 | 2 | 393 |
| Tree64x64, 4,161 entries | 4,160 | 4,161 | 4,226 | 66 | 195 |
| Depth96, 97 entries | 96 | 97 | 194 | 98 | 291 |

The flat workload uses one mount-checked open, one metadata read
from the pinned descriptor, and one close per child. There is an
additional readable open and close for each directory, which is a
separate cost from observing the child. The Go directory reader
keeps an 8 KiB kernel buffer across calls to `Readdirnames(128)`.
The 128-name limit controls the returned Go slice and DFS work
batch. It does not directly change the kernel buffer size.

A separate allocation profile recorded three complete flat scans.
Over those scans the NUL-terminated name conversion beneath the
`openat2` wrapper accounted for about 300,000 profiled objects and
4.58 MiB of cumulative allocation, or 63.6% of objects and 10.3%
of bytes. It accounted for about 1.1% of the historical CPU
samples. `Readdirnames` accounted for 27.6% of allocated bytes in
this allocation profile. Most of that was attributed to the line
that copies the name to an immutable string and appends it to the
batch slice. The index allocates its entry slabs as needed and
accounted for about 62.0% of bytes. That storage holds admitted
entries and their accounting state.

A second allocation profile used five scans of a prepared
cross-branch hard-link fixture. It had 17 directories below the
root, 128 source files and 16 aliases per source, for 2,194 entries.
The cross-branch `PathLess` call constructs both full paths to decide
which name owns the inode's contribution. That subtree accounted
for 61,446 allocation objects and 5.00 MiB, about 77.6% of objects
and 73.7% of bytes on this intentionally link-heavy fixture. The
existing same-parent fast path compares basenames directly. The
data shows name construction cost across branches and does not
quantify throughput gains or redundant map lookups.

### Candidate experiments

| Candidate | Expected effect and evidence | Risk and scope |
| --- | --- | --- |
| Compare hard-link paths across branches without building both strings | High potential allocation savings on cross-branch aliases. Preserve the current same-parent fast path. No benefit for ordinary unlinked leaves. | Moderate. Compare the exact raw byte stream including separators and prefixes. Use the materialized-path comparison as an independent oracle, including non-UTF-8 names and deep paths. Keep the current ownership and budget reservation rules. |
| Try larger bounded Go name batches while keeping `Readdirnames` | A small experiment, targeting fewer slice growth allocations and Go calls on wide directories. Input-name storage is still required by the index. The kernel buffer stays 8 KiB. | Low for the sequential path. Leave pooled work bounds alone. Measure live memory and depth as well as the wide case, since parent batches survive descent. A custom parser would require a separate test of buffer lifetime, partial reads, zero inodes and raw name bytes. |
| Reuse a bounded NUL-terminated name buffer at the syscall boundary | About one transient allocation per child is attributable to conversion, with a modest observed CPU share. Keep the underlying open and the same pathname bytes. | Moderate to high if a syscall wrapper changes. Preserve NUL rejection, long-name and architecture handling, argument lifetime, Go's blocking-syscall transitions, flags and errno mapping. Avoid unsafe aliasing of stored names to mutable buffers. |
| Reuse a readable, mount-checked directory descriptor for enumeration | Could remove one extra `openat` and matching `close` per successfully opened directory. Depth96 has 97 readable directory opens to examine, and the flat fixture has one. | High. A directory-entry type is only a hint. Verify type, identity and mount on the resulting descriptor and preserve the existing pin-based path for unknown type, replacement and unreadable directories. Keep admission and budget checks before enumeration. |
| Request only the metadata fields used by accounting | A narrower `statx` mask could avoid provider-specific work. The warm ext4 trace gives no evidence of a gain and the syscall count would remain the same. | Low implementation complexity with a strict correctness gate. Retain identity, link count, sizes, blocks and mount ID where required, keep checking `stx_mask`, and preserve fallback and missing-field behavior. |

The first focused candidate with direct evidence of avoidable work
is the cross-branch hard-link comparison. Bounded read batches
offer a separate low-risk experiment for ordinary flat scans.
Directory descriptor reuse is worth measuring on a directory-heavy
fixture as its own change. For leaf observations retain
`RESOLVE_NO_XDEV` (including same-device bind mounts), the pinned
descriptor and checked metadata. Closing the pin is required.
The syscall time share alone provides no evidence for removing
those operations. See the Linux documentation for [openat2
resolution](https://man7.org/linux/man-pages/man2/openat2.2.html),
[statx masks](https://man7.org/linux/man-pages/man2/statx.2.html)
and [directory records](https://man7.org/linux/man-pages/man2/getdents.2.html).

### Reproduction and acceptance

The new profiles used the prepared-scan test and Go diagnostics
above. Use the same Go toolchain, warm WSL 2 ext4 fixtures,
CPUs 2–5, `GOMAXPROCS=4`, and `DISKANNER_SCAN_WORKERS=1`. For
the allocation profiles replace the CPU-profile flag with
`-test.memprofile=FILE -test.memprofilerate=1`. Use three repetitions
for Flat and five for the cross-branch fixture. The latter has
`source/f000000` through `source/f000127` containing one byte each.
Create directories `d00` through `d15` and hard-link each source
file into each directory with its original basename. Use the test's
expected-entry parameter for each scan. Inspect both `alloc_objects`
and `alloc_space` with `go tool pprof -focus='internal/scan\.Run'`.
These are cumulative allocation profiles. For syscall counts, trace
the prepared Tree64x64 and Depth96 once each after priming.

For an approved prototype, require exact logical and allocated sizes,
mount and error handling, DFS IDs, hard-link ownership and the
budget-limited prefix. Exercise independent GNU `du` checks, raw
path bytes, directory replacement, symlinks, permission errors,
same-device mounts and the mount fallback, unavailable metadata,
cancellation and low descriptor limits. Keep the same logical
index budget and verify peak RSS and descriptors separately from
cumulative allocations. Keep the existing verified PTY p95 under
100 ms while scanning and after completion.

Use at least ten alternating pairs on the intended fixture and on
secondary fixtures such as Flat, Tree64x64 or Depth96. Start with a
target of at least 50% less cumulative allocation in the
cross-branch comparison stack. Require paired throughput evidence
with a 95% interval supporting the claimed speedup, and no
regression above 3% in secondary loads. If a result affects memory
without a throughput gain, report both outcomes. These profiles
and traces are attribution runs. Native Linux attribution runs
remain pending. The WSL 2 results do not justify further concurrent
architecture changes.

## Initial sequential baseline on native Fedora BTRFS

Recorded on 2027-01-02 at `0600ca9` on an ASUS TUF Gaming A15 running
Fedora Linux 45, kernel `7.3.11-300.fc45.x86_64`, with an AMD Ryzen 7
7445HS, 12 visible logical CPUs and 7.0 GiB RAM. The fixtures used
the home BTRFS subvolume on a LUKS2-encrypted NVMe SSD with
`compress=zstd:1`.
The laptop was on battery with the `quiet` platform profile and the
`powersave` CPU governor. The toolchain was `go1.27.5-X:nodwarf5`
for linux/amd64.

The versioned `BenchmarkScan` ran the four short workloads serially
with warm filesystem caches, one scan worker, `GOMAXPROCS=1`, and
the default 256 MiB logical index budget. Each timed scan validated
its root entry, entry count, issue and skipped-mount counts, and
index reservation against the sequential reference. The table shows
medians of three repetitions and the range of their per-operation
times.

| Workload | Entries | Median ms/op | Range ms/op | Entries/s | B/op | Allocations/op | Logical index B/entry |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| Wide4096 | 4,097 | 40.709 | 33.686–41.209 | 100,642 | 647,904 | 12,595 | 98.00 |
| Tree64x64 | 4,161 | 44.330 | 43.522–47.033 | 93,863 | 655,257 | 13,242 | 96.57 |
| Depth96 | 97 | 3.653 | 3.652–3.678 | 26,557 | 27,916 | 685 | 118.2 |
| Links4096 | 4,098 | 39.686 | 35.809–42.342 | 103,260 | 648,129 | 12,600 | 98.00 |

Set `TMPDIR` to a writable parent on BTRFS. On this host `/tmp`
is tmpfs.

```sh
TMPDIR=/path/to/temporary-parent-on-btrfs GOMAXPROCS=1 DISKANNER_SCAN_WORKERS=1 \
  go test ./internal/scan -run '^$' \
  -bench '^BenchmarkScan/(Wide4096|Tree64x64|Depth96|Links4096)$' \
  -benchmem -benchtime=250ms -count=3
```

`B/op` measures cumulative allocations per scan. Logical index
bytes report the index reservation. Peak RSS, cold-cache scans and
the million-entry workloads were outside this measurement. Use this
baseline for native Fedora/BTRFS follow-ups under the same conditions.
The historical WSL 2/ext4 results used a different environment and
are unsuitable for direct performance comparisons.
