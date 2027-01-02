#!/usr/bin/env python3
"""Compare two Diskanner summary binaries on the same immutable fixture."""

import argparse
import json
import os
from pathlib import Path
import re
import statistics
import subprocess
import tempfile
import time


def scan(binary, root, budget, workers):
    command = [str(binary)]
    if budget is not None:
        command.extend(("-index-budget", str(budget)))
    if workers is not None:
        command.extend(("-scan-workers", str(workers)))
    command.extend(("--", str(root)))
    with tempfile.TemporaryFile() as stdout, tempfile.TemporaryFile() as stderr:
        start = time.perf_counter_ns()
        with subprocess.Popen(command, stdout=stdout, stderr=stderr) as child:
            _, status, resources = os.wait4(child.pid, 0)
            elapsed = time.perf_counter_ns() - start
            child.returncode = os.waitstatus_to_exitcode(status)
        stdout.seek(0)
        stderr.seek(0)
        result = child.returncode, stdout.read(), stderr.read()
    return result, {"seconds": elapsed / 1e9, "peak_rss_kib": resources.ru_maxrss,
                    "user_seconds": resources.ru_utime, "system_seconds": resources.ru_stime}


def verify(result, entries, budget_stop):
    code, stdout, stderr = result
    progress = b"Partial" if budget_stop else b"Complete"
    expected_error = b'Scan stopped: "session index memory limit reached"\n' if budget_stop else b""
    lines = stdout.splitlines()
    if (code != int(budget_stop) or len(lines) != 7 or
            not lines[0].startswith(b"Root: ") or
            lines[1:3] != [b"Coverage: " + progress, f"Entries: {entries}".encode()] or
            not re.fullmatch(rb"Allocated: \d+ B", lines[3]) or
            not re.fullmatch(rb"Apparent: \d+ B", lines[4]) or
            lines[5:] != [b"Issues: 0", b"Skipped mounts: 0"] or stderr != expected_error):
        raise RuntimeError(f"unexpected fixture result: {result!r}")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--baseline", type=Path, required=True)
    parser.add_argument("--candidate", type=Path, required=True)
    parser.add_argument("--baseline-workers", type=int, choices=range(1, 17), metavar="N")
    parser.add_argument("--candidate-workers", type=int, choices=range(1, 17), metavar="N")
    parser.add_argument("--root", type=Path, required=True)
    parser.add_argument("--entries", type=int, required=True)
    parser.add_argument("--budget", type=int)
    parser.add_argument("--budget-stop", action="store_true")
    parser.add_argument("--pairs", type=int, default=10)
    args = parser.parse_args()
    if args.entries < 1 or args.pairs < 1 or (args.budget_stop and args.budget is None):
        parser.error("positive entries and pairs are required, and --budget-stop needs --budget")

    root = args.root.absolute()
    binaries = {"baseline": args.baseline.absolute(), "candidate": args.candidate.absolute()}
    workers = {"baseline": args.baseline_workers, "candidate": args.candidate_workers}
    reference, _ = scan(binaries["baseline"], root, args.budget, workers["baseline"])
    verify(reference, args.entries, args.budget_stop)
    prime, _ = scan(binaries["candidate"], root, args.budget, workers["candidate"])
    if prime != reference:
        raise RuntimeError(f"candidate prime differs from baseline: {prime!r} != {reference!r}")

    samples = []
    for pair in range(args.pairs):
        order = list(binaries) if pair % 2 == 0 else list(reversed(binaries))
        for label in order:
            result, metrics = scan(binaries[label], root, args.budget, workers[label])
            if result != reference:
                raise RuntimeError(f"{label} pair {pair + 1} differs from baseline: {result!r} != {reference!r}")
            samples.append({"pair": pair + 1, "variant": label, **metrics})

    summary = {}
    for label in binaries:
        group = [sample for sample in samples if sample["variant"] == label]
        seconds = [sample["seconds"] for sample in group]
        median = statistics.median(seconds)
        summary[label] = {"median_seconds": median, "min_seconds": min(seconds), "max_seconds": max(seconds),
                          "entries_per_second": args.entries / median,
                          "peak_rss_kib": max(sample["peak_rss_kib"] for sample in group)}
    print(json.dumps({"root": str(root), "expected_entries": args.entries, "budget": args.budget,
                      "workers": workers, "baseline_stdout": reference[1].decode(), "baseline_stderr": reference[2].decode(),
                      "baseline_exit": reference[0], "summary": summary, "samples": samples}, indent=2))


if __name__ == "__main__":
    main()
