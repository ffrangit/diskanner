# Diskanner — Agent Instructions

## Project overview

Diskanner is a modern, interactive disk usage analyzer for Linux, written in Go.

The project prioritizes correctness, performance, memory efficiency, reliability, maintainability, and a responsive terminal user interface.

The current technology stack includes Go, Bubble Tea v2, Lip Gloss v2, and Bubbles v2.

## Language and communication

- Always communicate with the user in Spanish.
- Provide explanations, implementation plans, progress updates, technical reports, audits, and approval requests in Spanish.
- Use English exclusively for repository and software content, including:
  - Source code and identifiers.
  - Code comments.
  - Technical documentation.
  - README and CHANGELOG files.
  - Commit messages.
  - GitHub issues, pull requests, and releases.
  - TUI and CLI text.
  - Error messages, warnings, logs, and help text.
  - Test names and descriptions.
- Preserve original commands, identifiers, and tool output when translation would alter their meaning.
- Do not switch the conversation language to English simply because the repository uses English.

## Git workflow

- Work directly on the `main` branch unless explicitly instructed otherwise.
- Create frequent, small, atomic local commits.
- Commit each coherent change after its relevant tests pass.
- Do not wait until an entire development phase is complete before committing.
- Create verified checkpoints before significant refactoring.
- Keep unrelated changes in separate commits.
- Review the staged diff before every commit.
- Local commits are authorized without individual approval.
- Pushes require explicit user approval.
- Do not create additional branches without authorization.
- Never rewrite history, force-push, or perform destructive Git operations without explicit authorization.
- Never discard, overwrite, or revert user changes without authorization.
- Never commit credentials, secrets, temporary files, compiled binaries, generated benchmark fixtures, or unnecessary artifacts.
- Report all commits created during each task, including their short hashes and messages.

## Commit conventions

Follow Conventional Commits using concise, descriptive English messages.

Use lowercase imperative descriptions without trailing punctuation.

Examples:

- `feat: add parallel filesystem scanning`
- `fix: prevent stale selection actions`
- `perf: reduce query allocations`
- `refactor: simplify scan lifecycle`
- `test: cover concurrent scan cancellation`
- `docs: document scanner architecture`
- `chore: update dependencies`
- `build: configure release targets`
- `ci: add automated race detection`
- `style: normalize code formatting`

Choose the prefix according to the actual purpose of the change. Do not use `chore` for features, bug fixes, or performance improvements.

## Architecture and code quality

- Preserve the separation between filesystem scanning, accounting, indexing, application logic, and presentation.
- Follow established Go conventions and idiomatic practices.
- Prefer simple, maintainable solutions over unnecessary abstractions.
- Avoid duplicated logic, dead code, accidental complexity, and unnecessary dependencies.
- Investigate root causes before implementing fixes.
- Do not introduce temporary workarounds that conceal underlying defects.
- Preserve the approved visual design unless explicitly instructed otherwise.
- Maintain compatibility with the minimum supported Go version declared by the project.
- Do not introduce breaking changes without justification and approval.

## Filesystem correctness

- Preserve the exact bytes of Linux filesystem paths.
- Never silently normalize or replace path bytes in a way that changes the scan target.
- Keep apparent and allocated size accounting distinct.
- Preserve deterministic hard-link accounting.
- Do not follow symbolic links unless explicitly required by an approved feature.
- Preserve mount boundary handling.
- Maintain accurate partial results when scans are interrupted or resource limits are reached.
- Never present incomplete results as complete.
- Preserve read-only filesystem behavior unless explicitly authorized to introduce destructive functionality.
- Never sacrifice accounting correctness for performance.

## Performance and memory

- Prefer algorithmic improvements over superficial micro-optimizations.
- Keep memory consumption bounded wherever practical.
- Avoid unnecessary allocations, copies, full-list materialization, and redundant sorting.
- Preserve exact ordering and deterministic results.
- Maintain cancellation responsiveness and prevent stale results from being published.
- Keep caches bounded and validate their ownership and revision before reuse.
- Maintain the interactive latency target of p95 below 100 ms for established reference workloads.
- Measure performance improvements using reproducible benchmarks.
- Distinguish logical index memory, retained query memory, cache memory, cumulative allocations, and total process RSS.
- Do not conceal processing costs through unmeasured background work or precomputation.
- Do not introduce speculative optimizations without evidence.
- Document performance limitations and platform-specific results accurately.

## Testing and verification

- Preserve existing tests and their guarantees.
- Never remove, disable, or weaken tests merely to obtain passing results.
- Add regression tests when fixing reproducible defects.
- Test edge cases, cancellation, partial results, resource limits, and concurrent behavior where applicable.
- Verify terminal behavior through real PTY integration tests when relevant.
- Ensure benchmark measurements validate the complete expected result.
- Use the versioned benchmark tools and documented reference workloads.
- Run appropriate verification commands, including:

  - `go test ./...`
  - `go test -race -shuffle=on ./...`
  - `go vet ./...`
  - `go mod verify`
  - `govulncheck ./...`

- Verify compatibility with the minimum supported Go version when relevant.
- Never claim that a test or verification passed unless it was actually executed.
- Report failures, limitations, and untested environments explicitly.

## Tool usage

- Use Serena for semantic code navigation and analysis when available.
- Use gopls for Go-specific language analysis when appropriate.
- Use Context7 to consult current library and framework documentation when necessary.
- Use RTK for supported commands to reduce unnecessary token consumption.
- Prefer targeted code inspection over repeatedly reading entire files.
- Avoid redundant exploration and verification that provides no additional evidence.
- Do not compromise correctness or verification quality solely to reduce token usage.

## Development scope and autonomy

- Make reasonable technical decisions within the authorized scope.
- Request approval before introducing major architectural changes outside that scope.
- Do not start new development phases without explicit authorization.
- Do not introduce unrelated features or refactorings.
- Distinguish actual defects, documented limitations, and future improvement opportunities.
- Do not automatically treat every optimization opportunity as a release blocker.
- Prefer completing well-defined development milestones over pursuing indefinite perfection.
- Communicate significant technical decisions, their rationale, and their trade-offs.

## Audits and release readiness

- Treat independent audits as verification tasks unless code modifications are explicitly authorized.
- Base findings on concrete evidence and reproducible behavior.
- Classify findings according to their actual severity.
- Distinguish correctness defects from performance limitations and optional improvements.
- Preserve the integrity of benchmark methodologies.
- Do not claim compatibility with platforms or environments that have not been tested.
- Resolve release-blocking defects before recommending publication.
- Keep non-blocking improvements documented for future development.
- Never push or publish changes without explicit user approval.

## Final reports

At the end of each task, provide a report in Spanish covering:

- Implemented changes.
- Relevant technical decisions.
- Tests and verification results.
- Performance and memory results, when applicable.
- Local commits created.
- Known limitations, failures, and remaining work.

Keep reports proportional to the complexity of the task. Avoid redundant explanations.

## Instruction precedence

These instructions apply to all development tasks within the Diskanner repository.

Explicit user instructions for the current task take precedence over these general rules.

If a task explicitly prohibits commits, pushes, code modifications, or starting a new development phase, respect those restrictions.
