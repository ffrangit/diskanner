# Diskanner

Diskanner is a Linux storage analyzer for native Linux and WSL 2. It provides a sequential metadata scanner, an in-memory session index, an interactive terminal explorer and a scriptable scan summary.

## Run

Use Go 1.26.0 or newer, from an ordinary user account.

```sh
go run ./cmd/diskanner-tui .
go build -o diskanner ./cmd/diskanner
go build -o diskanner-tui ./cmd/diskanner-tui
./diskanner-tui /path/to/directory
./diskanner /path/to/directory
./diskanner -index-budget 67108864 /path/to/directory
```

Interactive mode opens New Scan in a terminal. Enter a path, use Tab to choose automatic, directory tree or regular file scope, and press Enter. Each scan stays on one mount. Use the arrow keys or Vim keys to navigate and press `?` in Explorer or F1 for contextual help. Set `DISKANNER_THEME=light` or `DISKANNER_THEME=dark` to override terminal background detection.

For the scriptable summary, pass one directory or file to `diskanner`. Use `--` before a path that begins with a dash. A root symbolic link requires an explicit choice of its destination. Paths in command output are quoted. The summary reports observed allocated and apparent bytes, coverage, issue count and excluded mounts. A complete scan may contain excluded mounts. A partial scan can still contain useful observed byte totals. An unavailable metric is printed as `Unavailable`.

In summary mode the built command exits with 0 for a completed scan within scope, 1 for an error (including failure to write the summary) or partial result, 2 for incorrect usage and 130 for an interrupted scan. The first Ctrl+C requests cancellation and retains accepted observations while the command finishes its summary. A second Ctrl+C exits immediately with status 130. In interactive mode scan outcomes remain visible inside the session. Press `c` to cancel and `q` to quit, or use Ctrl+Q from an input field.

## Design and verification

- [Architecture and accounting](docs/architecture.md)
- [Interactive explorer design and controls](docs/tui.md)
- [Tests and baseline measurements](docs/benchmarks.md)

Repository content, terminal text and contributions use English.
