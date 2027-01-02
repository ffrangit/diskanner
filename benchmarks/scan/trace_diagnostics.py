#!/usr/bin/env python3
"""Summarize parsed Go traces, or prepare temporary observation group annotations."""

import argparse
from collections import Counter, defaultdict
import json
from pathlib import Path
import re
import sys


EVENT = re.compile(r"^M=-?\d+ P=-?\d+ G=(-?\d+) (\w+) Time=(\d+) (.*)$")
TRANSITION = re.compile(r'^GoID=(\d+) (\w+)->(\w+) Reason="([^"]*)"')
SYSCALL = re.compile(
    r"^\s+(?:golang.org/x/sys/unix|syscall)\.(openat2|openat|Statx|Fstat|Close|Getdents) @"
)


def events(lines):
    """Yield headers and only the stack details needed to classify an event."""
    header = None
    syscall = "other"
    stack = set()
    for line in lines:
        if line.startswith("M="):
            if header:
                yield header, syscall, stack
            match = EVENT.match(line)
            header = match.groups() if match else None
            syscall = "other"
            stack = set()
        elif header and line.startswith("\t"):
            if syscall == "other" and (match := SYSCALL.match(line)):
                syscall = match[1].lower()
            if "internal/scan.newObservationPool @" in line:
                stack.add("worker")
            if "internal/scan.(*observationPool).observe @" in line:
                stack.add("join")
    if header:
        yield header, syscall, stack


def durations(values):
    ordered = sorted(values)
    count = len(ordered)
    return {
        "count": count,
        "sum_ms": round(sum(ordered) / 1e6, 3),
        "p50_us": round(ordered[(count - 1) // 2] / 1e3, 3),
        "p95_us": round(ordered[(95 * count - 1) // 100] / 1e3, 3),
    }


def summarize(lines):
    started = end = coordinator = None
    workers = {}
    running = {}
    syscalls = defaultdict(list)
    states = defaultdict(list)
    groups = Counter()
    handoffs = Counter()
    join = []
    prefix_wait = []
    first_ready = None
    opens_in_flight = peak_opens_in_flight = 0
    for (goroutine, event, timestamp, detail), syscall, stack in events(lines):
        timestamp = int(timestamp)
        goroutine = int(goroutine)
        if event == "RegionBegin" and detail.endswith('Type="scan-diagnostics"'):
            if started is not None:
                raise ValueError("record exactly one diagnostic scan per trace")
            started, coordinator = timestamp, goroutine
        if started is None or end is not None:
            continue
        if event == "RegionEnd" and detail.endswith('Type="scan-diagnostics"'):
            end = timestamp
            continue
        if event == "Log":
            if 'Category="observation-group-size"' in detail:
                groups[int(detail.rsplit('"', 2)[-2])] += 1
                first_ready = None
            if 'Category="observation-first-ready"' in detail:
                first_ready = timestamp
            if 'Category="observation-send"' in detail:
                handoffs["send"] += 1
            if 'Category="observation-done"' in detail:
                handoffs["done"] += 1
        if event == "RegionEnd" and detail.endswith('Type="observation-join"') and first_ready is not None:
            prefix_wait.append(timestamp - first_ready)
        if event == "RegionBegin" and detail.endswith('Type="observation-join"'):
            join.append(timestamp)
        if event == "RegionEnd" and detail.endswith('Type="observation-join"'):
            join[-1] = timestamp - join[-1]
        if event != "StateTransition" or not (transition := TRANSITION.match(detail)):
            continue
        target, previous, current, reason = transition.groups()
        target = int(target)
        if previous == "NotExist" and "worker" in stack:
            workers[target] = 0
        if target != coordinator and target not in workers:
            continue
        if target in running:
            prior_time, label = running.pop(target)
            if prior_time > timestamp:
                raise ValueError("out-of-order timestamps")
            elapsed = timestamp - prior_time
            if previous == "Syscall":
                syscalls[label].append(elapsed)
                if label == "openat2":
                    opens_in_flight -= 1
            else:
                states[label].append(elapsed)
        if current == "Syscall":
            running[target] = timestamp, syscall
            if syscall == "openat2":
                opens_in_flight += 1
                peak_opens_in_flight = max(peak_opens_in_flight, opens_in_flight)
                if target in workers:
                    workers[target] += 1
        elif current == "Runnable" and target in workers:
            running[target] = timestamp, "worker runnable"
        elif current == "Waiting" and target in workers and reason == "chan receive":
            running[target] = timestamp, "worker receive"
        elif current == "Waiting" and target == coordinator and reason == "sync" and "join" in stack:
            running[target] = timestamp, "coordinator join blocked"
    if end is None or not syscalls["openat2"] or opens_in_flight:
        raise ValueError("expected a complete scan region with openat2 transitions")
    if groups and groups.total() != len(join):
        raise ValueError("expected one join for each observation group")
    if handoffs["send"] != handoffs["done"]:
        raise ValueError("expected one completion per dispatched task")
    return {
        "scan_ms": round((end - started) / 1e6, 3),
        "syscalls": {label: durations(values) for label, values in sorted(syscalls.items()) if values},
        "states": {label: durations(values) for label, values in sorted(states.items())},
        "openat2_by_worker": list(workers.values()),
        "peak_openat2_in_flight": peak_opens_in_flight,
        "group_sizes": dict(sorted(groups.items())),
        "task_handoffs": dict(handoffs),
        "join_region": durations(join) if join else None,
        "first_ready_to_join_end": durations(prefix_wait) if prefix_wait else None,
    }


def overlay(destination):
    """Build an overlay for a separate trace run with lightweight group markers."""
    original = Path(__file__).resolve().parents[2] / "internal/scan/observe_linux.go"
    source = original.read_text()
    ranged = "for i, result := range task.results" in source
    add = "p.group.Add(tasks)" if ranged else "p.group.Add(count)"
    send = 'trace.Log(p.ctx, "observation-send", "")'
    ready = 'trace.Log(ctx, "observation-first-ready", "")'
    done = 'trace.Log(ctx, "observation-done", "")'
    replacements = {
        '"os"': '"os"\n\t"runtime/trace"',
        "type observationTask struct {": "type observationTask struct {\n\tfirst bool",
        "type observationPool struct {": "type observationPool struct {\n\tctx context.Context",
        "p := &observationPool{": "p := &observationPool{\n\t\tctx: ctx,",
        "p.group.Done()": f'{done}\n\t\t\t\tp.group.Done()',
        add: f'trace.Logf(p.ctx, "observation-group-size", "%d", count)\n\t{add}',
        "p.group.Wait()": 'joined := trace.StartRegion(p.ctx, "observation-join")\n\tp.group.Wait()\n\tjoined.End()',
    }
    if ranged:
        entry_end = "*result = observation{node: node, err: err, open: err == nil}\n\t\t\t\t\t}"
        replacements[entry_end] = f"{entry_end}\n\t\t\t\t\tif task.first && i == 0 {{ {ready} }}"
        replacements["task := observationTask{parent:"] = "task := observationTask{first: i == 0, parent:"
        replacements["p.tasks <- task"] = f"{send}\n\t\tp.tasks <- task"
    else:
        replacements["p.group.Done()"] = f'if task.first {{ {ready} }}\n\t\t\t\t{replacements["p.group.Done()"]}'
        replacements["p.tasks <- observationTask{parent:"] = (
            f"{send}\n\t\tp.tasks <- observationTask{{first: i == 0, parent:"
        )
    for old, new in replacements.items():
        if source.count(old) != 1:
            raise ValueError(f"expected one occurrence of {old!r} in {original}")
        source = source.replace(old, new)
    destination.mkdir()
    modified = destination.resolve() / original.name
    modified.write_text(source)
    config = destination.resolve() / "overlay.json"
    config.write_text(json.dumps({"Replace": {str(original): str(modified)}}))
    print(config)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--overlay", type=Path, metavar="TEMP_DIRECTORY")
    args = parser.parse_args()
    if args.overlay:
        overlay(args.overlay)
    else:
        print(json.dumps(summarize(sys.stdin), indent=2))


if __name__ == "__main__":
    main()
