"""Expected rows for immutable Diskanner benchmark fixtures."""

from array import array
from bisect import bisect_right
from functools import lru_cache
from itertools import accumulate, chain, islice
import json
import os


WIDE_FILES = 1_000_000
BRANCH_FILES = 1_000


def sizes(path):
    stat = path.stat()
    return stat.st_blocks * 512, stat.st_size


def index_bytes(entries, name_bytes):
    # On the reference 64-bit Linux build, each slab holds 128 88-byte entries.
    slabs = (entries + 127) // 128
    return slabs * (128 * 88 + 32) + name_bytes


def flat_index_bytes(root, entries):
    # The generated files have eight-byte names and no hard links.
    return index_bytes(entries, len(os.fsencode(root)) + (entries - 1) * 8)


class RankedView:
    """Find ranks and windows in a fixed key order restricted to a scan prefix."""

    block_size = 1024

    def __init__(self, identities, positions):
        self.identities = identities
        self.positions = positions
        self.indices = None
        if not isinstance(identities, range):
            self.indices = array("i", [-1]) * len(positions)
            for index, identity in enumerate(identities):
                self.indices[identity] = index
        # Count accepted entries in each name/size-order block by binary search.
        self.blocks = [array("I", sorted(positions[i] for i in identities[start:start + self.block_size]))
                       for start in range(0, len(identities), self.block_size)]

    @lru_cache(maxsize=24)
    def counts(self, accepted):
        return tuple(accumulate((bisect_right(block, accepted) for block in self.blocks), initial=0))

    def rank(self, accepted, identity):
        if identity is None or self.positions[identity] > accepted:
            return None
        if self.indices is None:
            if identity not in self.identities:
                return None
            index = self.identities.index(identity)
        else:
            index = self.indices[identity]
            if index < 0:
                return None
        block, _ = divmod(index, self.block_size)
        before = self.identities[block * self.block_size:index]
        return self.counts(accepted)[block] + sum(self.positions[i] <= accepted for i in before)

    def window(self, accepted, start, limit):
        counts = self.counts(accepted)
        if not 0 <= start < counts[-1]:
            return []
        block = bisect_right(counts, start) - 1
        remaining = (self.identities[i] for i in range(block * self.block_size, len(self.identities))
                     if self.positions[self.identities[i]] <= accepted)
        skip = start - counts[block]
        return list(islice(remaining, skip, skip + limit))

    def moves_between(self, before, after, anchor, selected, delta):
        if anchor is None or selected is None:
            return False
        first = max(before, self.positions[anchor], self.positions[selected])
        if first > after:
            return False
        start, end = self.rank(first, anchor), self.rank(first, selected)
        if start is None or end is None:
            return False
        target = max(0, min(start + delta, self.counts(first)[-1] - 1))
        if end == target:
            return True
        # Entries can only be inserted between these two identities. Their
        # distance changes at most one rank per accepted entry, so the endpoint
        # distances bound the exact moves at any intervening revision.
        direction = 1 if delta > 0 else -1
        initial = direction * (end - start)
        final = direction * (self.rank(after, selected) - self.rank(after, anchor))
        return 0 <= initial <= abs(delta) <= final


class Directory:
    """Sibling names in byte order, with one-based filesystem observation ranks."""

    def __init__(self, positions, *, names=None, directories=False, values=None):
        self.positions = positions
        self.names = names
        self.ids = {name: i for i, name in enumerate(names)} if names is not None else None
        self.directories = directories
        self.values = values or {}

    def name(self, identity):
        return self.names[identity] if self.names is not None else f"f{identity:07d}"

    def label(self, identity):
        return self.name(identity) + ("/" if self.directories else "")

    def identity(self, label):
        name = label.rstrip("/")
        if self.ids is not None:
            return self.ids.get(name)
        if len(name) == 8 and name.startswith("f") and name[1:].isascii() and name[1:].isdigit():
            identity = int(name[1:])
            if identity < len(self.positions):
                return identity
        return None

    def value(self, identity, metric):
        return self.values.get(identity, (0, 0))[metric == "Apparent"]

    def view(self, metric, order, search, filter_name):
        if order == "Name" or not self.values:
            metric = "Allocated"
        return self._view(metric, order, search.lower(), filter_name)

    @lru_cache(maxsize=12)
    def _view(self, metric, order, search, filter_name):
        identities = range(len(self.positions))
        if (filter_name == "Directories" and not self.directories or
                filter_name == "Non-directories" and self.directories):
            return RankedView(range(0), self.positions)
        if search:
            identities = array("I", (i for i in identities if search in self.name(i).lower()))
        if order != "Name" and self.values:
            # In the wide fixture only the markers have a nonzero value.
            nonzero = {i for i in self.values if self.value(i, metric)}
            if nonzero:
                sign = -1 if order == "Largest first" else 1
                eligible = (i for i in identities if i in nonzero)
                weighted = sorted(eligible, key=lambda i: (sign * self.value(i, metric), i))
                zeros = (i for i in identities if i not in nonzero)
                identities = array("I", chain(weighted, zeros) if sign < 0 else chain(zeros, weighted))
        return RankedView(identities, self.positions)


class Fixture:
    def __init__(self, root, directory, *, wide=None, branch_files=0, budget=0):
        self.root = root
        self.budget = budget or (256 << 20)
        self.root_directory = directory
        self.wide = wide
        self.branch_files = branch_files
        self.total = 1 + len(directory.positions) * (branch_files + 1)
        if wide is not None:
            self.total += len(wide.positions)
        self.limit = self.total
        if budget:
            if wide is not None or directory.directories or budget < flat_index_bytes(root, 1):
                raise ValueError("benchmark budgets require a flat fixture and room for the root")
            self.limit = bisect_right(range(1, self.total + 1), budget,
                                      key=lambda entries: flat_index_bytes(root, entries))

    def accepts_count(self, status, observed):
        if status == "Complete":
            return observed == self.limit == self.total
        if status == "Partial":
            return observed == self.limit < self.total
        return status in ("Scanning", "Cancelled") and 1 <= observed <= self.limit

    def directory(self, path, observed):
        if path == self.root:
            stride = self.branch_files + 1
            count = (observed - 1 + stride - 1) // stride
            return self.root_directory, min(len(self.root_directory.positions), count)
        if path == self.root / "wide" and self.wide is not None:
            return self.wide, observed - 2
        raise ValueError(f"directory outside the benchmark fixture: {path}")

    def reserved_bytes(self, observed):
        directory, accepted = self.directory(self.root, observed)
        if directory.names is None:
            return flat_index_bytes(self.root, observed)
        names = len(os.fsencode(self.root))
        if accepted:
            # Named siblings in each generated fixture have the same width.
            names += len(os.fsencode(directory.names[0])) * accepted
        names += (observed - 1 - accepted) * 8
        return index_bytes(observed, names)

    def value(self, path, directory, identity, metric, observed):
        value = directory.value(identity, metric)
        if path == self.root and self.wide is not None:
            # Only the two marker files can contribute to the nested root row.
            value += sum(self.wide.value(i, metric) for i in self.wide.values
                         if self.wide.positions[i] <= observed - 2)
        return value


def wide_directory(path, markers=None):
    positions = array("I")
    values = {}
    if markers is None:
        positions = array("I", [0]) * WIDE_FILES
        with os.scandir(path) as files:
            for rank, entry in enumerate(files, 1):
                name = entry.name
                if (len(name) != 8 or not name.startswith("f") or not name[1:].isascii()
                        or not name[1:].isdigit() or int(name[1:]) >= WIDE_FILES):
                    raise ValueError(f"unexpected file in flat fixture: {name}")
                positions[int(name[1:])] = rank
        if 0 in positions:
            raise ValueError("flat fixture must contain all one million files")
    else:
        data = json.loads(markers.read_text())
        with (markers.parent / data["ranks"]).open("rb") as source:
            positions.fromfile(source, WIDE_FILES)
        for name in (data["allocated"], data["apparent"]):
            values[int(name[1:])] = sizes(path / name)
    return Directory(positions, values=values)


def reference_fixture(root, budget, markers):
    if markers is not None:
        wide = root / "wide"
        directory = Directory([1], names=("wide",), directories=True, values={0: sizes(wide)})
        return Fixture(root, directory, wide=wide_directory(wide, markers), budget=budget)
    if root.name == "million":
        with os.scandir(root) as branches:
            observed = {entry.name: rank for rank, entry in enumerate(branches, 1)}
        names = tuple(f"d{i:04d}" for i in range(1_000))
        if observed.keys() != set(names):
            raise ValueError("branched fixture must contain all one thousand directories")
        directory = Directory([observed[name] for name in names], names=names, directories=True,
                              values={i: sizes(root / name) for i, name in enumerate(names)})
        return Fixture(root, directory, branch_files=BRANCH_FILES, budget=budget)
    return Fixture(root, wide_directory(root), budget=budget)
