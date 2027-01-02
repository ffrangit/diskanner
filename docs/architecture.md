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

Go 1.25.6 was the phase 1 minimum. Its Linux `Readdirnames` implementation preserves valid directory entries with a zero inode number, which some filesystems return during enumeration. The integrated terminal dependencies raise the module minimum to Go 1.26.0. The pinned `golang.org/x/sys` dependency supplies descriptor-relative calls and kernel structures.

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

Streaming enumeration uses batches of 128 names. Both commands default to sequential observation. `-scan-workers N` accepts 1–16 and enables a bounded pool within the active directory when `N` is above one and there is descriptor headroom. One writer admits results in depth-first order. The coordinator joins each group before admitting it, and every task borrows its directory descriptor for that group only. At most twice the requested worker count of observation slots are shared across queued tasks and results, including retained results in ancestor directories. The synchronous path supplies progress when retained results fill the window. Descriptor pressure discards unadmitted results and switches the remainder of the scan to synchronous observation. Cancellation stops admission, joins started observations and closes pending nodes. A filesystem call already in progress can delay cleanup.

A persistent database would enable larger sessions at the cost of disk traffic and lifecycle management. Its adoption depends on measured retention costs and target datasets.

## Phase 2 and later

Phase 2 adds `internal/app` for scan lifecycle, navigation and queries, and `internal/tui` for events and terminal rendering. The summary command remains available. The [interactive design](tui.md) describes how live observations are published and how the interface presents them.

The phase 2 interaction target is p95 below 100 ms from input to a verified view on million-entry fixtures. The benchmark procedure reports cold opens, cached navigation, and actions that seek an exact window separately. Phase 3 will extend measurements to native Linux and Windows-backed WSL mounts and evaluate bounded parallelism against the sequential scanner.

Global ranking, cross-directory search, persisted indexes and comparisons are later work. Filesystem management actions require their own identity revalidation and approval before development.

## References

- [Go 1.25.6 directory enumeration fix](https://github.com/golang/go/issues/76620)
- [Go system packages and module requirements](https://github.com/golang/sys/blob/v0.45.0/go.mod)
- [Linux path resolution and mount restrictions](https://man7.org/linux/man-pages/man2/openat2.2.html)
- [Linux metadata and mount IDs](https://man7.org/linux/man-pages/man2/statx.2.html)
- [GNU du](https://www.gnu.org/software/coreutils/manual/html_node/du-invocation.html)
