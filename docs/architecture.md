# Architecture and accounting

## Phase 1

The scan is sequential, session-local and read-only. A path is inspected using metadata, without opening file contents or changing the scanned tree. Directory enumeration may update access times according to filesystem mount policy. Reads use the caller's ordinary permissions.

| Package | Responsibility |
| --- | --- |
| `cmd/diskanner` | Wire interrupt cancellation to a scan, print a quoted summary and set the process exit code. |
| `internal/scan` | Own a traversal, bound the active directory stack, classify errors and close the index on every traversal exit. |
| `internal/scan/linuxfs` | Pin filesystem objects, enforce mount scope and normalize Linux metadata. |
| `internal/analysis` | Represent both byte metrics and their availability, check overflow and select hard-link owners. |
| `internal/store` | Store stable parent/child IDs, individual observations and coverage. Roll up contributions and provide cursor-based pages in observation order. |

Go 1.25.6 is the project minimum. Its Linux `Readdirnames` implementation preserves valid directory entries with a zero inode number, which some filesystems return during enumeration. The pinned `golang.org/x/sys v0.45.0` dependency supplies descriptor-relative calls and kernel structures. The CLI, traversal and accounting need only the standard library beyond that adapter and Linux error constants.

## Filesystem observations

- The supplied root establishes the mount. Linux resolves intermediate components of the user-supplied path normally. The final component is pinned using `O_PATH | O_NOFOLLOW`; a root symlink, including one with trailing slashes, is reported to the caller. A regular file is a valid single-entry scan.
- Child names come from the open parent directory. `openat2` with `RESOLVE_NO_XDEV` prevents crossings into nested mounts, including bind mounts. When that facility is unavailable, the adapter compares the root and pinned child's `statx` mount IDs. An unverifiable boundary yields a partial result. A verified mount crossing yields an uncharged placeholder and increments the separate skipped-mount count.
- A directory is reopened for enumeration through its pinned descriptor and `.`. Replacing its old pathname with a symlink cannot redirect enumeration. Children that disappear between enumeration and observation remain visible as issues. Sockets, FIFOs, symlinks and devices are measured through metadata descriptors.
- The scan represents an interval. Directory renames, modifications to link counts or inode reuse during that interval can affect the observation. A scan has no snapshot isolation. An open filesystem call may also delay cancellation.
- Permission errors and other local failures attach to the affected entry. Coverage propagates towards the root. An unopened root path returns an error and an empty session. If its metadata was available but its contents were unreadable, the session retains that directory's own size and a permission issue.
- Rooted traversal holds at most 128 active enumeration descriptors plus a small constant number of transient descriptors. At that depth, the directory's metadata is kept and its descendants are marked unobserved. A lower process descriptor limit can cause an earlier local read error.

## Interpreting a result

`Own` holds the observed inode metadata. Allocated bytes are the kernel block count multiplied by 512. Apparent bytes use the reported logical size. Both include directory metadata. A sparse file can therefore have a large apparent size and a small allocation. A known zero differs from unavailable metadata. Metric-specific missing flags propagate through charged totals; overflowing sums saturate and are marked unavailable. An unreadable or unobserved subtree carries partial coverage separately. Its parent's total counts the observed contributions.

All observed names remain in the index. Multiply linked non-directories have a single charged owner for each device/inode pair. The smallest observed full path in raw byte order owns the contribution. Other aliases retain their own sizes and contribute zero. This makes a static tree's branch totals independent of enumeration order. Directory totals include their own charged size. Reflinks, compression, open unlinked files and filesystem metadata outside the observed tree limit comparisons with volume usage or reclaimable space.

## Index and resource policy

The index uses slabs of 128 records, 1-based IDs, parent IDs and sibling links. A directory page uses a child ID as a continuation cursor. Only the root label and each entry's basename are retained; full paths are constructed on demand. A reverse pass computes totals and propagates partial coverage after traversal, cancellation or budget exhaustion. A single writer owns a session until it is finalized. Repeated finalization has no effect.

The provisional default index budget is 256 MiB. Callers may set `scan.Options.IndexBudget` in bytes; zero selects the default. The scanner charges slab storage, directory-entry name bytes, an allowance for slab pointers and 96 bytes per inode registered for hard-link attribution. This is a logical retention budget. Runtime allocator overhead, GC, directory buffers, descriptors and temporary paths also affect RSS. A reached limit returns a partial session and an explicit stop reason. If an entry fits but its first-seen hard-link identity cannot be registered, its observed bytes still contribute before the scan stops. A non-directory root needs no attribution table. If even the root cannot be retained, the index is empty.

Streaming enumeration uses batches of 128 names. Sequential scanning supplies the reference for any future worker-pool experiment. A persistent database would enable larger sessions at the cost of disk traffic and lifecycle management. Its adoption depends on measured retention costs and target datasets.

## Approved next phases

1. Introduce `internal/app` for session lifecycle, navigation and cancellable paged queries. Give each scan and query a generation so stale responses cannot replace a newer view. Publish stable revisions before permitting live reads of an active index.
2. Introduce `internal/tui` with Bubble Tea v2, Lip Gloss v2 and Bubbles v2. Keep terminal events and rendering in presentation. Explorer, inspector and issues share breadcrumbs, proportional usage bars, a windowed table and a contextual action bar. Support arrow/Vim keys, mouse, clear focus markers and text coverage labels across color profiles. Keep navigation responsive while progress updates are coalesced. Implement directory-local search, filtering and sorting outside rendering.
3. Measure keyboard latency, memory and throughput on native Linux, WSL 2 Linux storage and a Windows-backed mount. Evaluate bounded parallelism against the sequential reference with identical fixtures. The proposed interaction target is p95 below 100 ms from input to updated view during a million-entry scan.
4. Evaluate global ranking, cross-directory search, persisted indexes and comparisons once session budgets are measured. Filesystem management actions require their own identity revalidation and approval before development.

The default metric is allocated bytes. The default scope is one mount. The default index is bounded and in memory. Worker counts, final budget, layout thresholds and the open-source license remain open for review.

## Explorer design for phase 2

The initial route is New scan → Explorer. Inspector shows a selected entry's own bytes, charged contribution and coverage. Issues links back to its entry and preserves the previous selection. Empty directories, empty search results, permission failures, cancelled scans and skipped mounts have distinct English labels. Use a numeric share plus a proportional bar; label a partial denominator as “Share of observed”. Keep IEC units in the table and exact bytes in the inspector.

The wide layout places the inspector beside the table. At intermediate widths drop the graphical share before the numeric size. In compact terminals move details to their own view. Use a calm terminal background, teal active surfaces, cyan focus, amber partial coverage and red blocking errors. A selection marker, active panel label and text state remain usable in monochrome. Validate light, dark, ANSI 16-color and True Color rendering. Escape control characters in displayed filenames.

Arrow keys and Vim keys navigate. Enter opens, Tab changes focus, / searches locally, f filters, s sorts, m changes metric, i opens issues and ? shows help. Esc closes the active input or panel. Contextual actions and help share their bindings. Support mouse selection, scrolling and breadcrumb navigation. Preserve selection by entry ID when order changes. Keep progress indeterminate until meaningful totals exist.

## References

- [Go 1.25.6 directory enumeration fix](https://github.com/golang/go/issues/76620)
- [Go system packages and module requirements](https://github.com/golang/sys/blob/v0.45.0/go.mod)
- [Linux path resolution and mount restrictions](https://man7.org/linux/man-pages/man2/openat2.2.html)
- [Linux metadata and mount IDs](https://man7.org/linux/man-pages/man2/statx.2.html)
- [GNU du](https://www.gnu.org/software/coreutils/manual/html_node/du-invocation.html)
