#!/usr/bin/env python3
"""Measure key-to-verified-frame latency on a Linux pseudoterminal."""

import argparse
import errno
import fcntl
import json
import math
import os
import platform
import pty
import re
import select
import statistics
import struct
import subprocess
import termios
import time
from pathlib import Path

import pyte

from oracle import reference_fixture

WIDTH, HEIGHT = 120, 28
TABLE_WIDTH = 79
TABLE_START = 6
PAGE_ROWS = HEIGHT - 9
FIRST_WINDOW = 128


def now():
    return time.perf_counter_ns()


class Screen(pyte.Screen):
    def backtab(self, count=1, **kwargs):
        for _ in range(count or 1):
            self.cursor.x = max((x for x in self.tabstops if x < self.cursor.x), default=0)

    def scroll_sequence(self, down, count):
        y = self.cursor.y
        top, bottom = self.margins or (0, self.lines - 1)
        self.cursor.y = top if down else bottom
        for _ in range(count or 1):
            (self.reverse_index if down else self.index)()
        self.cursor.y = y

    def scroll_up(self, count=1, **kwargs):
        self.scroll_sequence(False, count)

    def scroll_down(self, count=1, **kwargs):
        self.scroll_sequence(True, count)


class Stream(pyte.ByteStream):
    csi = {**pyte.ByteStream.csi, "Z": "backtab", "S": "scroll_up", "T": "scroll_down"}
    events = pyte.ByteStream.events | {"backtab", "scroll_up", "scroll_down"}


class Terminal:
    def __init__(self, binary, args, width=WIDTH, height=HEIGHT):
        self.master, self.slave = pty.openpty()
        fcntl.ioctl(self.slave, termios.TIOCSWINSZ, struct.pack('HHHH', height, width, 0, 0))
        self.original = termios.tcgetattr(self.slave)
        removed = ('GOMAXPROCS', 'GOMEMLIMIT', 'GOGC', 'NO_COLOR', 'COLORTERM')
        env = {key: value for key, value in os.environ.items() if key not in removed}
        env.update(TERM='xterm-256color', DISKANNER_THEME='dark', COLORTERM='truecolor')

        def setup():
            os.setsid()
            fcntl.ioctl(self.slave, termios.TIOCSCTTY, 0)

        try:
            self.process = subprocess.Popen(
                [str(binary), *map(str, args)], stdin=self.slave, stdout=self.slave,
                stderr=self.slave, env=env, preexec_fn=setup)
        except BaseException:
            os.close(self.master)
            os.close(self.slave)
            raise
        self.proc = Path(f'/proc/{self.process.pid}')
        self.screen = Screen(width, height)
        self.stream = Stream(self.screen)
        self.res = []
        self.last_sample = 0
        self.last_screen = 0
        self.alt_off = False
        self.output_tail = b''

    def sample(self, force=False):
        time_ns = now()
        if not force and time_ns - self.last_sample < 20_000_000:
            return
        self.last_sample = time_ns
        try:
            st = {}
            for line in (self.proc / 'status').read_text().splitlines():
                name, _, value = line.partition(':')
                if name in ('VmRSS', 'VmHWM', 'Threads'):
                    st[name] = int(value.split()[0])
            if not st.get('VmRSS'):
                return
            st['FDs'] = len(list((self.proc / 'fd').iterdir()))
            st['time_ns'] = time_ns
            self.res.append(st)
        except (FileNotFoundError, ProcessLookupError):
            pass

    def pump(self, timeout=0.025):
        if select.select([self.master], [], [], timeout)[0]:
            try:
                data = os.read(self.master, 65536)
            except OSError as e:
                if e.errno == errno.EIO:
                    return
                raise
            if data:
                self.last_screen = now()
                combined = self.output_tail + data
                self.alt_off = self.alt_off or b'\x1b[?1049l' in combined
                self.output_tail = combined[-8:]
                self.stream.feed(data)
        self.sample()

    @property
    def lines(self):
        return self.screen.display

    def text(self):
        return '\n'.join(line.rstrip() for line in self.lines)

    def scan_status(self):
        return self.lines[0].split()[-1] if self.lines[0].split() else ''

    def wait(self, condition, timeout=6):
        deadline = time.monotonic() + timeout
        while not condition():
            if time.monotonic() > deadline or self.process.poll() is not None:
                return False
            self.pump()
        return True

    def key(self, data):
        stamp = now()
        os.write(self.master, data)
        return stamp

    def finish(self, code=0):
        assert self.wait(lambda: self.process.poll() is not None, 6), self.text()
        self.pump(0)
        assert self.process.returncode == code, self.process.returncode
        assert self.alt_off, 'alternate screen was not released'
        assert self.original == termios.tcgetattr(self.slave), 'termios was not restored'

    def close(self):
        if self.process.poll() is None:
            self.process.kill()
            self.process.wait()
        os.close(self.master)
        os.close(self.slave)


ROW = re.compile(r"^(› |  )(wide/|d\d{4}/|f\d{7})\s+.*?(\d+(?:\.\d+)? (?:B|KiB|MiB|GiB|TiB))\s*$")
COUNT = re.compile(r"^\s*(\d+) entries\b")
INDEX = re.compile(r"^\s*Index (.+?) / (.+?)\s*$")
POSITION = re.compile(r"\b(\d+)/(\d+)\s*$")


def human(value):
    if value < 1024:
        return f"{value} B"
    for power, unit in enumerate(("KiB", "MiB", "GiB", "TiB"), 1):
        if value < 1024 ** (power + 1):
            return f"{value / 1024 ** power:.1f} {unit}"
    raise ValueError(value)


def percentile(values, fraction):
    return sorted(values)[math.ceil(len(values) * fraction) - 1]


class Measurement:
    def __init__(self, args):
        self.args = args
        self.fixture = reference_fixture(args.root, args.budget, args.markers)
        self.observed = 0
        if args.markers:
            for metric in ("Allocated", "Apparent"):
                self.fixture.wide.view(metric, "Largest first", "", "All entries")
        else:
            self.fixture.root_directory.view("Allocated", "Name", "", "All entries")
        flags = ["-index-budget", args.budget] if args.budget else []
        if args.scan_workers is not None:
            flags.extend(("-scan-workers", args.scan_workers))
        self.terminal = Terminal(args.binary, [*flags, args.root])
        self.results = []
        self.final_screen = ""

    def count(self, lines=None):
        match = COUNT.match((self.terminal.lines if lines is None else lines)[4])
        return int(match[1]) if match else 0

    def rows(self):
        return [match.groups() for line in self.terminal.lines[TABLE_START:HEIGHT - 2]
                if (match := ROW.match(line[:TABLE_WIDTH]))]

    def selected(self):
        return next((name for mark, name, _ in self.rows() if mark == "› "), None)

    def moved_between(self, directory, before, anchor, selected, delta, metric, order):
        observed = self.count()
        inventory, accepted = self.fixture.directory(directory, observed)
        _, previous = self.fixture.directory(directory, before)
        view = inventory.view(metric, order, "", "All entries")
        return view.moves_between(previous, accepted, inventory.identity(anchor), inventory.identity(selected), delta)

    def frame(self, directory, selected, metric, order, *, search="", filter_name="All entries", leader=None):
        t = self.terminal
        lines = t.lines
        status, observed = t.scan_status(), self.count(lines)
        if observed < self.observed or not self.fixture.accepts_count(status, observed):
            return False
        if lines[1].rstrip() != f"Root {self.args.root}":
            return False
        child = directory != self.args.root
        if child != lines[2].rstrip().endswith(" › wide") or (child and observed < 2):
            return False
        if re.search(rf"\b{metric} contribution\s*$", lines[5][:TABLE_WIDTH]) is None:
            return False

        inventory, accepted = self.fixture.directory(directory, observed)
        view = inventory.view(metric, order, search, filter_name)
        expected_total = view.counts(accepted)[-1]
        notice = f"Sort: {order}   Filter: {filter_name}"
        if search:
            notice += f"   Search: {search}"
        stop = {"Partial": "session index memory limit reached", "Cancelled": "context canceled"}.get(status)
        capacity = PAGE_ROWS - (stop is not None)
        storage = TABLE_START + capacity
        index = INDEX.fullmatch(lines[storage])
        if index is None or index.groups() != (human(self.fixture.reserved_bytes(observed)), human(self.fixture.budget)):
            return False
        if stop is not None and lines[storage + 1].rstrip() != stop:
            return False
        table = [line[:TABLE_WIDTH] for line in lines[TABLE_START:storage]]
        if expected_total == 0:
            empty = "No matching entries" if search or filter_name != "All entries" else "Empty directory"
            if (selected is not None or lines[-2].rstrip() != notice or table[0].strip() != empty
                    or any(line.strip() for line in table[1:])):
                return False
            self.observed = observed
            return True

        position = POSITION.search(lines[-2])
        if position is None or lines[-2][:position.start()].rstrip() != notice:
            return False
        rank, total = map(int, position.groups())
        if total != expected_total or not 1 <= rank <= expected_total:
            return False
        count = min(expected_total, capacity)
        table_rows = [ROW.fullmatch(line) for line in table[:count]]
        if not all(table_rows) or any(line.strip() for line in table[count:]):
            return False
        rows = [match.groups() for match in table_rows]
        offsets = [i for i, (mark, _, _) in enumerate(rows) if mark == "› "]
        if len(offsets) != 1:
            return False
        offset = offsets[0]
        start = rank - 1 - offset
        if (not 0 <= start <= expected_total - count or rows[offset][1] != selected
                or leader is not None and rows[0][1] != leader):
            return False
        expected = view.window(accepted, start, count)
        values = [self.fixture.value(directory, inventory, i, metric, observed) for i in expected]
        if [(name, size) for _, name, size in rows] != [
                (inventory.label(i), human(value)) for i, value in zip(expected, values)]:
            return False
        sidebar = TABLE_WIDTH + 1
        if lines[TABLE_START][sidebar:].strip() != selected.rstrip("/"):
            return False
        for delta, label in ((7, "Allocated"), (8, "Apparent")):
            exact = re.fullmatch(rf"{label}\s+(\d+) B", lines[TABLE_START + delta][sidebar:].strip())
            value = self.fixture.value(directory, inventory, expected[offset], label, observed)
            if exact is None or int(exact[1]) != value:
                return False
        self.observed = observed
        return True

    def wait(self, predicate, timeout=45):
        assert self.terminal.wait(predicate, timeout), self.terminal.text()

    def action(self, name, keys, predicate):
        t = self.terminal
        before, count = t.scan_status(), self.count()
        selected = self.selected()
        stamp = t.key(keys)
        ok = t.wait(lambda: t.last_screen >= stamp and predicate(), 12)
        elapsed = round((t.last_screen - stamp) / 1e6, 3) if ok else None
        self.results.append({
            "action": name, "start_status": before, "end_status": t.scan_status(),
            "before_entries": count, "latency_ms": elapsed, "matched": ok,
            "after_entries": self.count(),
            "selected_before": selected, "selected_after": self.selected(),
            "breadcrumb_after": t.lines[2].rstrip(), "order_after": t.lines[-2].rstrip(),
            "metric_after": t.lines[5][:TABLE_WIDTH].rstrip(),
        })
        assert ok, f"{name}: correct frame did not arrive\n{t.text()}"

    def start(self):
        t = self.terminal
        self.wait(lambda: "New Scan" in t.lines[0])
        t.sample(force=True)
        t.key(b"\r")
        self.wait(lambda: self.selected() is not None)

    def name_order(self):
        for title in ("Smallest first", "Name"):
            self.terminal.key(b"s")
            self.wait(lambda: f"Sort: {title}   Filter: All entries" in self.terminal.lines[-2])

    def selection_or_metric(self, directory, selection_key, metric, order, switch=False):
        chosen = self.selected()
        if switch:
            metric = "Apparent" if metric == "Allocated" else "Allocated"
            self.action("metric", b"m", lambda: self.frame(directory, chosen, metric, order))
            return chosen, metric
        before = self.count()
        delta = 1 if selection_key == b"j" else -1

        def moved():
            actual = self.selected()
            return (actual not in (None, chosen) and self.frame(directory, actual, metric, order)
                    and self.moved_between(directory, before, chosen, actual, delta, metric, order))

        self.action("selection", selection_key, moved)
        return self.selected(), metric

    def interactions(self, metric, status, pairs=None):
        t = self.terminal
        t.key(b"\x1b[H")
        self.wait(lambda: self.selected() is not None and re.search(r"\b1/\d+\s*$", t.lines[-2]) is not None
                  and self.frame(self.args.root, self.selected(), metric, "Name"))
        i = 0
        while t.scan_status() == status and (pairs is None or i < pairs):
            self.wait(lambda: t.scan_status() != status or (
                self.selected() is not None and len(self.rows()) >= 2
                and self.frame(self.args.root, self.selected(), metric, "Name")), timeout=12)
            if t.scan_status() != status:
                break
            rows = [name for _, name, _ in self.rows()]
            move = b"k" if rows.index(self.selected()) else b"j"
            _, metric = self.selection_or_metric(self.args.root, move, metric, "Name")
            if i % 4 == 0:
                _, metric = self.selection_or_metric(self.args.root, move, metric, "Name", switch=True)
            i += 1
            # Leave room for ordinary periodic scan updates between keys.
            t.pump(.025)
        return metric

    def selection_case(self):
        t = self.terminal
        self.start()
        self.name_order()
        current = self.interactions("Allocated", "Scanning")
        final = "Partial" if self.fixture.limit < self.fixture.total else "Complete"
        self.wait(lambda: t.scan_status() == final and self.selected() is not None
                  and self.frame(self.args.root, self.selected(), current, "Name"))
        self.interactions(current, final, pairs=20)

    def cancellation_case(self):
        t = self.terminal
        root = self.args.root
        self.start()
        self.name_order()
        self.wait(lambda: t.scan_status() != "Scanning" or (
            self.count() >= self.args.cancel_after and self.selected() is not None
            and self.frame(root, self.selected(), "Allocated", "Name")))
        assert t.scan_status() == "Scanning", "scan completed before the cancellation sample"
        self.action("cancel", b"c", lambda: t.scan_status() == "Cancelled" and self.selected() is not None
                    and self.frame(root, self.selected(), "Allocated", "Name"))

    def deep_windows(self, directory, allocated, sparse, status):
        t = self.terminal
        pages = FIRST_WINDOW // PAGE_ROWS + 1

        def rank_frame(metric, target, selected=None):
            row = self.selected()
            if row is None or (selected is not None and row != selected):
                return False
            if not self.frame(directory, row, metric, "Largest first"):
                return False
            rank = int(POSITION.search(t.lines[-2])[1]) - 1
            return rank == target(self.count())

        def first(_):
            return 0

        def page(label, keys, delta):
            before, anchor = self.count(), self.selected()

            def moved():
                row = self.selected()
                return (row is not None and self.frame(directory, row, "Allocated", "Largest first")
                        and self.moved_between(directory, before, anchor, row, delta, "Allocated", "Largest first"))

            self.action(label, keys, moved)

        for _ in range(self.args.window_samples):
            if t.scan_status() != status:
                break
            page("end_window", b"\x1b[F", self.fixture.total)
            for i in range(1, pages + 1):
                name = "page_up_window" if i == pages else "page_up"
                page(name, b"\x1b[5~", -PAGE_ROWS)
            self.action("home_window", b"\x1b[H", lambda: rank_frame("Allocated", first, allocated))
            for i in range(1, pages + 1):
                name = "page_down_window" if i == pages else "page_down"
                page(name, b"\x1b[6~", PAGE_ROWS)
            self.action("home_window", b"\x1b[H", lambda: rank_frame("Allocated", first, allocated))
            self.action("metric_distinct", b"m", lambda: self.frame(
                directory, allocated, "Apparent", "Largest first", leader=sparse))
            self.action("selection", b"k", lambda: rank_frame("Apparent", first, sparse))
            self.action("metric_outside_window", b"m", lambda: self.frame(directory, sparse, "Allocated", "Largest first"))
            self.action("home_window", b"\x1b[H", lambda: rank_frame("Allocated", first, allocated))

    def navigation_case(self):
        t = self.terminal
        root = self.args.root
        wide = root / "wide"
        data = json.loads(self.args.markers.read_text())
        allocated, apparent = data["allocated"], data["apparent"]
        self.start()
        if self.args.phase == "complete":
            self.wait(lambda: t.scan_status() == "Complete" and self.count() == self.fixture.total)
        else:
            self.wait(lambda: self.count() >= self.args.min_active_entries)
            assert t.scan_status() == "Scanning", "active cold-open threshold reached after scanning"
        assert self.frame(root, "wide/", "Allocated", "Largest first"), t.text()
        self.action("cold_open", b"\r", lambda: self.frame(wide, allocated, "Allocated", "Largest first"))
        if self.args.deep == "windows" and self.args.phase == "active":
            self.deep_windows(wide, allocated, apparent, "Scanning")
        for i in range(12):
            metric = "Apparent" if i % 2 == 0 else "Allocated"
            leader = apparent if metric == "Apparent" else allocated
            self.action("metric_distinct", b"m", lambda: self.frame(wide, allocated, metric, "Largest first", leader=leader))
        self.action("parent", b"h", lambda: self.frame(root, "wide/", "Allocated", "Largest first"))
        if self.args.phase == "active":
            for _ in range(30):
                if t.scan_status() != "Scanning":
                    break
                self.action("warm_open", b"\r", lambda: self.frame(wide, allocated, "Allocated", "Largest first"))
                self.action("parent", b"h", lambda: self.frame(root, "wide/", "Allocated", "Largest first"))
        self.wait(lambda: t.scan_status() == "Complete" and self.frame(root, "wide/", "Allocated", "Largest first"))
        for _ in range(20):
            self.action("warm_open", b"\r", lambda: self.frame(wide, allocated, "Allocated", "Largest first"))
            self.action("parent", b"h", lambda: self.frame(root, "wide/", "Allocated", "Largest first"))
        if self.args.deep:
            self.action("warm_open", b"\r", lambda: self.frame(wide, allocated, "Allocated", "Largest first"))
            if self.args.deep == "windows":
                if self.args.phase == "complete":
                    self.deep_windows(wide, allocated, apparent, "Complete")
            elif self.args.deep == "end":
                def end_frame():
                    row = self.selected()
                    if row is None or not self.frame(wide, row, "Allocated", "Largest first"):
                        return False
                    rank, count = map(int, POSITION.search(t.lines[-2]).groups())
                    return rank == count

                self.action("end_full_ranks", b"\x1b[F", end_frame)
            else:
                self.action("metric_distinct", b"m", lambda: self.frame(
                    wide, allocated, "Apparent", "Largest first", leader=apparent))
                self.action("selection", b"k", lambda: self.frame(wide, apparent, "Apparent", "Largest first"))
                self.action("metric_full_ranks", b"m", lambda: self.frame(wide, apparent, "Allocated", "Largest first"))

    def run(self):
        t = self.terminal
        try:
            if self.args.cancel_after:
                self.cancellation_case()
            elif self.args.markers:
                self.navigation_case()
            else:
                self.selection_case()
            self.final_screen = t.text()
            t.sample(force=True)
            t.key(b"q")
            t.finish()
        finally:
            if not self.final_screen:
                self.final_screen = t.text()
            t.close()
            self.report()

    def report(self):
        groups = {}
        for sample in self.results:
            stage = f"{sample['start_status']}→{sample['end_status']}"
            label = f"{sample['action']}/{stage}"
            groups.setdefault(label, []).append(sample)
        summary = {}
        for label, samples in groups.items():
            values = [item["latency_ms"] for item in samples if item["matched"]]
            summary[label] = {"count": len(values), "timeouts": len(samples) - len(values)}
            if values:
                summary[label].update(
                    p50_ms=statistics.median(values), p95_ms=percentile(values, .95), max_ms=max(values))
        report = {
            "environment": {"kernel": platform.release(), "platform": platform.machine(),
                            "pty": [WIDTH, HEIGHT], "term": "xterm-256color"},
            "fixture": str(self.args.root), "budget_bytes": self.args.budget,
            "binary": str(self.args.binary), "phase": self.args.phase, "scan_workers": self.args.scan_workers,
            "summary": summary, "samples": self.results,
            "memory": self.terminal.res,
            "peak_rss_kib": max((row["VmHWM"] for row in self.terminal.res), default=None),
            "peak_sampled_fds": max((row["FDs"] for row in self.terminal.res), default=None),
            "final_screen": self.final_screen,
            "index_display": next((match.groups() for line in self.final_screen.splitlines()
                                   if (match := INDEX.match(line))), None),
        }
        self.args.output.write_text(json.dumps(report, indent=2) + "\n")
        print(json.dumps({"summary": summary, "peak_rss_kib": report["peak_rss_kib"]}, indent=2))


def main():
    if not __debug__:
        raise RuntimeError("Run without Python optimization to keep frame verification enabled")
    parser = argparse.ArgumentParser(description="Diskanner events timed to verified terminal frames")
    parser.add_argument("--binary", type=Path, required=True)
    parser.add_argument("--root", type=Path, required=True)
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--budget", type=int, default=0)
    parser.add_argument("--scan-workers", type=int, choices=range(1, 17), metavar="N")
    parser.add_argument("--cancel-after", type=int, metavar="ENTRIES", help="Time cancellation at this scan count")
    parser.add_argument("--markers", type=Path, help="Run opening and reopening against the nested fixture")
    parser.add_argument("--phase", choices=("active", "complete"), default="active")
    parser.add_argument("--min-active-entries", type=int, default=400_000)
    parser.add_argument("--deep", choices=("end", "metric", "windows"), help="Probe a rank outside the initial page")
    parser.add_argument("--window-samples", type=int, default=6)
    args = parser.parse_args()
    if args.cancel_after is not None and (args.cancel_after < 2 or args.markers or args.budget):
        parser.error("cancellation requires a count above one and an unmarked fixture without a budget override")
    args.root, args.binary = args.root.absolute(), args.binary.absolute()
    Measurement(args).run()


if __name__ == "__main__":
    main()
