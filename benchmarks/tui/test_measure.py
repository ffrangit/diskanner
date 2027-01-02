"""Frame acceptance tests for the PTY benchmark and the explorer."""

from contextlib import redirect_stdout
from io import StringIO
import os
from pathlib import Path
from tempfile import TemporaryDirectory
from types import SimpleNamespace
import unittest
from unittest.mock import patch

from measure import HEIGHT, PAGE_ROWS, TABLE_START, TABLE_WIDTH, Measurement, human
from oracle import Directory, Fixture, flat_index_bytes


class ExplorerTests(unittest.TestCase):
    @unittest.skipUnless(os.environ.get("DISKANNER_TEST_TUI"), "set DISKANNER_TEST_TUI to a built explorer")
    def test_two_worker_scan_with_uneven_names(self):
        with TemporaryDirectory() as work:
            root = Path(work) / "uneven"
            root.mkdir()
            files = 133
            for i in range(files):
                (root / f"f{i:07d}").touch()
            positions = [0] * files
            for position, name in enumerate(os.listdir(root), 1):
                positions[int(name[1:])] = position
            fixture = Fixture(root, Directory(positions))
            args = SimpleNamespace(binary=Path(os.environ["DISKANNER_TEST_TUI"]).resolve(),
                                   root=root, budget=0, markers=None, scan_workers=2, phase="complete",
                                   cancel_after=None, output=Path(work) / "report.json")
            with patch("measure.reference_fixture", return_value=fixture):
                controller = Measurement(args)
            with redirect_stdout(StringIO()):
                controller.run()
            self.assertEqual(controller.count(controller.final_screen.splitlines()), files + 1)
            self.assertEqual({sample["action"] for sample in controller.results}, {"metric", "selection"})
            self.assertTrue(all(sample["matched"] for sample in controller.results))


class FrameTests(unittest.TestCase):
    def setUp(self):
        work = TemporaryDirectory()
        self.addCleanup(work.cleanup)
        self.root = Path(work.name)
        self.lines = [""] * HEIGHT
        self.lines[1] = f"Root {self.root}"
        self.lines[5] = "› Name   Observed share   Apparent contribution"
        self.controller = Measurement.__new__(Measurement)
        self.controller.args = SimpleNamespace(root=self.root)
        self.controller.observed = 0
        self.controller.terminal = SimpleNamespace(lines=self.lines, scan_status=lambda: "Complete")
        self.inventory(range(1, 771))
        self.populate(770, PAGE_ROWS)

    def inventory(self, positions, **kwargs):
        self.controller.fixture = Fixture(self.root, Directory(positions, **kwargs))
        self.controller.observed = 0
        self.lines[4] = f"{len(positions) + 1} entries  ·  0 issues  ·  0 skipped mounts"

    def populate(self, total, rows, *, rank=1, order="Name", metric="Apparent",
                 search="", filter_name="All entries"):
        self.lines[5] = f"› Name   Observed share   {metric} contribution"
        notice = f"Sort: {order}   Filter: {filter_name}"
        if search:
            notice += f"   Search: {search}"
        self.lines[-2] = f"{notice}   {rank}/{total}" if total else notice
        for i in range(PAGE_ROWS):
            self.lines[TABLE_START + i] = ""
        status = self.controller.terminal.scan_status()
        stop = {"Partial": "session index memory limit reached", "Cancelled": "context canceled"}.get(status)
        storage = TABLE_START + PAGE_ROWS - (stop is not None)
        fixture = self.controller.fixture
        reserved = fixture.reserved_bytes(self.controller.count())
        self.lines[storage] = f"Index {human(reserved)} / {human(fixture.budget)}"
        if stop is not None:
            self.lines[storage + 1] = stop
        if not total:
            self.lines[TABLE_START] = "  No matching entries"
            return
        if isinstance(rows, int):
            rows = [(f"f{i:07d}", "0 B", (0, 0)) for i in range(rows)]
        for i, (name, value, _) in enumerate(rows):
            mark = "› " if i == 0 else "  "
            row = f"{mark}{name}   {value}"
            self.lines[TABLE_START + i] = row.ljust(TABLE_WIDTH + 1) + (f" {name.rstrip('/')}" if i == 0 else "")
        for delta, label, value in zip((7, 8), ("Allocated", "Apparent"), rows[0][2]):
            line = TABLE_START + delta
            self.lines[line] = self.lines[line].ljust(TABLE_WIDTH + 1) + f"  {label}   {value} B"

    def frame(self, selected="f0000000", metric="Apparent", order="Name", **kwargs):
        return self.controller.frame(self.root, selected, metric, order, **kwargs)

    def test_complete_and_small_viewports(self):
        self.assertTrue(self.frame())
        self.inventory(range(1, 4))
        self.populate(3, 3)
        self.assertTrue(self.frame())

    def test_partial_viewport_reserves_a_stop_line(self):
        self.controller.terminal.scan_status = lambda: "Partial"
        self.controller.fixture = Fixture(self.root, Directory(range(1, 771)), budget=flat_index_bytes(self.root, 33))
        self.lines[4] = "33 entries  ·  0 issues  ·  0 skipped mounts"
        self.populate(32, PAGE_ROWS - 1)
        self.assertTrue(self.frame())
        self.populate(32, PAGE_ROWS)
        self.assertFalse(self.frame())
        self.populate(31, PAGE_ROWS - 1)
        self.lines[4] = "32 entries  ·  0 issues  ·  0 skipped mounts"
        self.assertFalse(self.frame())

    def test_cancelled_viewport_validates_the_observed_prefix(self):
        self.controller.terminal.scan_status = lambda: "Cancelled"
        self.lines[4] = "33 entries  ·  0 issues  ·  0 skipped mounts"
        self.populate(32, PAGE_ROWS - 1)
        self.assertTrue(self.frame())
        self.lines[TABLE_START + PAGE_ROWS] = "session index memory limit reached"
        self.assertFalse(self.frame())
        self.populate(770, PAGE_ROWS - 1)
        self.assertFalse(self.frame())

    def test_rejects_missing_rows_and_gaps(self):
        for remaining in (1, PAGE_ROWS - 1):
            with self.subTest(remaining=remaining):
                self.populate(770, remaining)
                self.assertFalse(self.frame())
        self.populate(770, PAGE_ROWS)
        self.lines[TABLE_START + 2] = ""
        self.assertFalse(self.frame())

    def test_rejects_incoherent_inspector_and_rank(self):
        self.lines[TABLE_START] = self.lines[TABLE_START][:TABLE_WIDTH] + "  other-f0000000"
        self.assertFalse(self.frame())
        self.populate(770, PAGE_ROWS)
        line = TABLE_START + 8
        self.lines[line] = self.lines[line][:TABLE_WIDTH + 1] + "  Apparent   4096 B"
        self.assertFalse(self.frame())
        self.populate(770, PAGE_ROWS)
        line = TABLE_START + 7
        self.lines[line] = self.lines[line][:TABLE_WIDTH + 1] + "  Allocated   4096 B"
        self.assertFalse(self.frame())
        self.populate(770, PAGE_ROWS)
        self.lines[-2] = "Sort: Name   Filter: All entries   770/770"
        self.assertFalse(self.frame())

    def test_rejects_short_viewport_with_underreported_total(self):
        self.assertTrue(self.frame())
        self.lines[-2] = self.lines[-2].replace("1/770", "1/771")
        self.assertFalse(self.frame())
        self.lines[-2] = self.lines[-2].replace("1/771", "1/770")
        self.lines[-2] = self.lines[-2].replace("1/770", "1/3")
        for index in range(TABLE_START + 3, TABLE_START + PAGE_ROWS):
            self.lines[index] = " " * TABLE_WIDTH + self.lines[index][TABLE_WIDTH:]
        self.assertFalse(self.frame())

    def test_rejects_plausible_but_wrong_rank_for_first_entry(self):
        self.assertTrue(self.frame())
        self.lines[-2] = self.lines[-2].replace("1/770", "2/770")
        self.assertFalse(self.frame())

    def test_rejects_omitted_entry_in_full_sorted_viewport(self):
        self.assertTrue(self.frame())
        previous = TABLE_START + PAGE_ROWS - 2
        last = previous + 1
        next_name = f"f{PAGE_ROWS:07d}"
        self.lines[previous] = self.lines[last]
        self.lines[last] = self.lines[last].replace(f"f{PAGE_ROWS - 1:07d}", next_name, 1)
        self.assertFalse(self.frame())

    def test_accepts_growth_in_observation_order_and_rejects_future_entries(self):
        self.inventory([5, 1, 4, 2, 3, 6])
        self.controller.terminal.scan_status = lambda: "Scanning"
        self.lines[4] = "3 entries"
        self.populate(2, [("f0000001", "0 B", (0, 0)), ("f0000003", "0 B", (0, 0))])
        self.assertTrue(self.frame("f0000001"))
        self.populate(2, [("f0000000", "0 B", (0, 0)), ("f0000001", "0 B", (0, 0))])
        self.assertFalse(self.frame())
        self.lines[4] = "6 entries"
        self.populate(5, 5)
        self.assertTrue(self.frame())
        self.lines[TABLE_START + PAGE_ROWS] = "Index 64.0 MiB / 256.0 MiB"
        self.assertFalse(self.frame())
        self.lines[4] = "3 entries"
        self.populate(2, [("f0000001", "0 B", (0, 0)), ("f0000003", "0 B", (0, 0))])
        self.assertFalse(self.frame("f0000001"))

    def test_validates_metric_search_and_filter_together(self):
        self.inventory(range(1, 12), values={1: (4096, 17), 2: (0, 8192)})
        kwargs = {"order": "Largest first", "search": "F000000", "filter_name": "Non-directories"}
        rows = [("f0000002", "8.0 KiB", (0, 8192)), ("f0000001", "17 B", (4096, 17))]
        rows.extend((f"f{i:07d}", "0 B", (0, 0)) for i in (0, *range(3, 10)))
        self.populate(10, rows, **kwargs)
        self.assertTrue(self.frame("f0000002", **kwargs))
        self.populate(10, [rows[1], rows[0], *rows[2:]], **kwargs)
        self.assertFalse(self.frame("f0000001", **kwargs))
        self.populate(10, [*rows[:-1], ("f0000010", "0 B", (0, 0))], **kwargs)
        self.assertFalse(self.frame("f0000002", **kwargs))
        kwargs["filter_name"] = "Directories"
        self.populate(0, 0, **kwargs)
        self.assertTrue(self.frame(None, **kwargs))

    def test_page_movement_can_survive_growth_before_the_frame_arrives(self):
        directory = Directory([4, 1, 2, 5, 3, 6])
        view = directory.view("Allocated", "Name", "", "All entries")
        self.assertTrue(view.moves_between(3, 6, 4, 1, -2))
        self.assertFalse(view.moves_between(3, 6, 4, 0, -2))
        self.assertTrue(view.moves_between(3, 6, 4, 1, -3))
        self.assertFalse(view.moves_between(6, 6, 4, 1, -2))
        self.assertTrue(view.moves_between(3, 6, 1, 4, 19))
        self.assertFalse(view.moves_between(3, 6, 1, 2, 19))
