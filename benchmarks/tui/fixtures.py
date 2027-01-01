#!/usr/bin/env python3
"""Prepare temporary ext4 fixtures for the interactive and query benchmarks."""

import argparse
import json
import os
from array import array
from pathlib import Path


def empty(path):
    fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
    os.close(fd)


def create(base):
    tree = base / "million"
    wide = base / "nested" / "wide"
    tree.mkdir()
    wide.mkdir(parents=True)
    names = [f"f{i:07d}" for i in range(1000)]
    for i in range(1000):
        leaf = tree / f"d{i:04d}"
        leaf.mkdir()
        for name in names:
            empty(leaf / name)
    for i in range(1_000_000):
        empty(wide / f"f{i:07d}")


def prepare_markers(base):
    """Give two early accepted children different metric orders."""
    directory = base / "nested" / "wide"
    metadata = base / "markers.json"
    if metadata.exists():
        raise FileExistsError(metadata)
    # Index observation order for the independent, active-scan rank oracle.
    # The temporary rank file lives beside the fixtures, outside scan scope.
    by_name = array("I", [0]) * 1_000_000
    with os.scandir(directory) as children:
        a, b = next(children).name, next(children).name
        by_name[int(a[1:])], by_name[int(b[1:])] = 1, 2
        for rank, child in enumerate(children, 3):
            by_name[int(child.name[1:])] = rank
    (directory / a).write_bytes(b"x" * 17)
    os.truncate(directory / b, 2 << 20)
    stat_a, stat_b = (directory / a).stat(), (directory / b).stat()
    if not (stat_a.st_blocks > stat_b.st_blocks and stat_a.st_size < stat_b.st_size):
        raise RuntimeError("fixture filesystem did not produce distinct metric leaders")
    ranks = base / "wide-ranks.bin"
    with ranks.open("wb") as output:
        by_name.tofile(output)
    metadata.write_text(json.dumps({"allocated": a, "apparent": b, "ranks": ranks.name}) + "\n")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("action", choices=("create", "markers"))
    parser.add_argument("workspace", type=Path, help="Existing empty temporary directory for new fixtures")
    args = parser.parse_args()
    if args.action == "create":
        create(args.workspace)
    else:
        prepare_markers(args.workspace)


if __name__ == "__main__":
    main()
