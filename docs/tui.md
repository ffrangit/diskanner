# Interactive explorer

Run `go run ./cmd/diskanner-tui .` from an interactive Linux terminal with Go 1.26.0 or newer. Omit the final path to enter it in New Scan. `go run ./cmd/diskanner .` still prints the existing summary for scripts. Separate executables share the same scanner and keep terminal dependencies outside the summary binary.

New Scan lets the caller choose automatic, directory tree or regular file scope. Explicit scope is checked against the pinned root. Every scope stays on one mount. The first explorer results appear as the sequential scan accepts entries. Counts and ratios describe observed entries and bytes. The volume's total capacity and a scan completion percentage are outside this view.

Paths enter the scanner as supplied. The Linux terminal reader protects bracketed paste payloads before Bubble Tea decodes them. If the editor cannot display a path literally, New Scan shows a read-only escaped representation and keeps the original bytes for Enter. Ctrl+U clears that value before another edit. The form rejects NUL, an unrecognized paste, and payloads over 64 KiB. Terminal keyboard events that cannot be represented as path text are rejected when reported by the decoder. Provide a command-line path argument to transmit bytes the terminal or clipboard changes, or when the path itself contains the bracketed paste terminator. The bracketed paste protocol has no quoting for a literal terminator.

A bracketed paste must end with a delimiter in the same CSI encoding as its opener. If a terminal sends an incomplete or mismatched frame, the reader waits for the matching delimiter and treats subsequent keystrokes, including Ctrl+Q, as payload. If the terminal can finish the frame, use Ctrl+U in the path field to discard the recovered contents before retrying. Otherwise send SIGTERM to Diskanner from another shell and restart with the path as an argument.

| Action | Input |
| --- | --- |
| Navigate or open | Arrow keys, Vim keys, Enter |
| Move by page or jump to an edge | Page Up, Page Down, Home, End |
| Change focus | Tab, Shift+Tab |
| Open a breadcrumb | Focus with Tab, select with Left or Right, then Enter |
| Search the current directory | `/`, then type. Enter keeps the search and Esc restores the previous search |
| Cycle sort order, filter or size metric | `s`, `f`, `m` |
| Open Inspector or Issues | `v`, `i` |
| Locate a selected issue | Enter in Issues |
| Return or close a view | Esc |
| Cancel an active scan or request a new one | `c`, `r` |
| Open contextual help or quit | `?` or F1, `q` or Ctrl+Q |

The mouse selects rows and breadcrumbs and scrolls lists. Explorer remembers selection by entry ID and the scroll offset per directory. A row's share uses the observed contribution of its directory as the denominator. The summary share compares the open directory with the observed root. Wide terminals put Inspector next to the table. Medium terminals keep the size and numeric shares, and compact layouts use a dedicated Inspector. The design uses semantic colors adjusted for the terminal background and color profile. Markers and text identify selection, focus and status in monochrome. Set `DISKANNER_THEME=light` or `DISKANNER_THEME=dark` to override automatic background detection.

## Data flow

- `internal/scan` still owns the filesystem operations and applies the phase 1 hard-link, mount and budget rules. Interactive scans maintain provisional rollups in the same index. A single writer publishes revisions after complete observation transactions. Filesystem syscalls stay outside the read lock. Unavailable provisional metrics may recover when finalization recomputes the exact totals from charged entries.
- `internal/app` owns scan and query state. A new scan waits for an earlier scan to release its session after cancellation. A listing captures compact observations under the read lock. The table, Inspector and both metric orders use that revision. Paths for issues can be resolved separately since indexed names and parent IDs are immutable within a generation. Scan generations and query versions keep stale results from replacing the current view.
- `internal/tui` handles messages, keys, drawing and themes. It asks for progress at most every 250 ms during traversal and coalesces requests while one listing query is in flight. Rendering reads only the visible window. Terminal-bound names, paths and filesystem error text are escaped. Inspector shows the metadata retained by the scan and never reopens the selected path.

A wide directory query publishes an exact total count and a window of
absolute ranks. Home and End retain the smallest or largest keys in the
requested order. For a page movement or metric switch outside the current
window, the query reads the selected entry by ID and counts the matching keys
strictly before it. Two bounded heaps keep its closest predecessors and
successors, with room for the requested movement and the visible page. The
query sorts those candidates and constructs the Inspector observations from
the same index revision. Name and issue order can share one window across
metrics. A different metric window is reused only if it comes from the same
revision.

Let (n) be the number of entries examined and (w) the requested window
size. An exact window normally takes one pass with (O(n \log w)) worst-case time
and (O(w)) temporary and retained query memory, apart from matching and
comparing names. A normal viewport asks for at least 128 ranks. Each heap
is limited to 512 candidates. A centered query retains the anchor and
bounded neighborhoods on both sides. Retaining a second metric window still
uses (O(w)) memory. Large bursts of movement can continue from the edge
of a returned window before publishing the requested rank. Append-only
leaf revisions extend the first or last window using only new children.
Directory rollups or edits to existing leaves require a fresh read. An
anchored refresh may try the previous edge first and then make a second pass
to center the window if that edge no longer contains the selected entry.

Keyset pagination still needs a pass to find adjacent keys when there is
no ordered index. Array-based Quickselect finds a rank in expected linear
time and needs the candidate array. A maintained order-statistic index
would add per-entry storage and would update both metric orders with scan
mutations. Bounded heaps keep work on demand, use the existing exact
comparator, and require no changes to the scanner's write path.
[Priority queue analysis](https://algs4.cs.princeton.edu/24pq/) and
[Quickselect space analysis](https://people.orie.cornell.edu/vc333/orie5270/lectures/04/).

Explorer keeps up to eight recent directory projections with a combined logical retention limit of 96 MiB, evicting the least recently used first. The current view, a query in flight and allocator overhead may raise process memory above that estimate. The cache belongs to the active scan. Queries independently check the producing job, directory, view and revision before reusing observations and orders. Both metrics share an order when the keys are equivalent. A cheap metric switch uses the existing revision while retaining the selected identity. A larger viewport requests a wider projection when its visible rows no longer fit, subject to the candidate limits. When leaving search with Esc, the old selection and list stay together until the response can restore the saved selection, scroll and Inspector in one update. Opening rows and Inspector is unavailable while the requested query version differs from the applied version.

Capture and ranking check cancellation between batches. Full-list filtering and sorting run after releasing the read lock. Exact cold openings and changed filters still inspect all accepted children, with bounded space for the window. Window queries hold a stable index read while matching entries, maintaining the heaps and sorting the retained candidates. During an active scan, that read can delay the scanner's next index write. Reducing contention on uncached window reads is future work. A filesystem operation in progress can delay scan cancellation. Directory ordering and contributions can change as new entries and hard-link owners are observed.

The results screen retains entry, issue and skipped-mount counts alongside the stop reason. Compact labels use `ent`, `iss`, and `mnt` for these counts. The Index row reports used and allowed logical index bytes. Query observations, ranking arrays and sort scratch space have separate costs. Process RSS includes Go runtime and allocator overhead as well as live scan and query state.

On Linux the renderer writes through an independently opened nonblocking terminal descriptor. A stalled write has a 250 ms deadline. A write failure cancels the program and its workers and preserves the cause. External cancellation reaches the same lifetime before terminal teardown. The TUI verifies restoration of the input termios state on return. If the terminal cannot accept output, display reset sequences are best effort and may require a terminal reset once output resumes. A disconnected terminal or a filesystem syscall stuck in the kernel limits what the process can restore or cancel.

## Verification

Run `go test ./...`, `go test -race -shuffle=on ./...`, `go vet ./...` and `go mod verify`. The tests exercise live accounting, stale responses, scope, navigation, search, cancel, key and mouse events, layouts, empty states, issues, and color profile rendering. Linux PTY tests exercise real pasted paths, fast search and filter keystrokes, and terminal restoration after cancellation and the write deadline. For a manual session, open a tree with nested directories, start a scan, resize the terminal, use Issues or Inspector, switch metrics and return through the breadcrumbs. For cancellation, use a large directory and press `c` while Scanning is visible.

See [the benchmark procedure](benchmarks.md#reproducing-the-interactive-measurements) for latency and memory measurements. Native Linux and Windows-backed WSL measurements remain pending. The scanner remains sequential.
