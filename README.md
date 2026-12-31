# Diskanner

Diskanner is a Linux storage analyzer for native Linux and WSL 2. The first phase provides a sequential metadata scanner, an in-memory session index and a small command that prints a scan summary.

## Run

Use Go 1.25.6 or newer, from an ordinary user account.

```sh
go run ./cmd/diskanner .
go build -o diskanner ./cmd/diskanner
./diskanner /path/to/directory
./diskanner -index-budget 67108864 /path/to/directory
```

Pass one directory or file. Use `--` before a path that begins with a dash. A root symbolic link requires an explicit choice of its destination. Paths in command output are quoted. The summary reports observed allocated and apparent bytes, coverage, issue count and excluded mounts. A complete scan may contain excluded mounts. A partial scan can still contain useful observed byte totals. An unavailable metric is printed as `Unavailable`.

The built command exits with 0 for a completed scan within scope, 1 for an error (including failure to write the summary) or partial result, 2 for incorrect usage and 130 for an interrupted scan. The first Ctrl+C requests cancellation and retains accepted observations while the command finishes its summary. A second Ctrl+C exits immediately with status 130.

## Design and verification

- [Architecture and accounting](docs/architecture.md)
- [Tests and baseline measurements](docs/benchmarks.md)

Repository content, terminal text and contributions use English. The interactive explorer is planned for a later phase.
