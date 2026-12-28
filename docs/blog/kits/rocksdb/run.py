#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""RocksDB: requests next to the compaction threads of the same process, and batch jobs.

Needs librocksdb-dev. The database is on tmpfs (--dir), so the threads compete for CPU, not for a disk.
"""
import shutil
import subprocess
import os
import sys

DIR = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, os.path.join(DIR, "..", "common"))
import bench  # noqa: E402


class RocksDB:
    __doc__ = __doc__
    name, dir, boost_comm, helper_comm = "kv", DIR, r"^kv-(read|write)$", r"^rocksdb:low"
    programs = ["kvstore"]
    arms = ["eevdf-solo", "eevdf-weighted", "eevdf-nice", "eevdf-fifo", "gthulhu-kernel", "gthulhu-kernel-boost"]

    @staticmethod
    def args(ap):
        ap.add_argument("--readers", type=int, default=2)
        ap.add_argument("--interval-us", type=float, default=2000, help="time between requests, per reader")
        ap.add_argument("--gets", type=int, default=50, help="lookups per request")
        ap.add_argument("--writes-per-s", type=float, default=20000)
        ap.add_argument("--compactions", type=int, default=os.cpu_count(), help="compaction threads")
        ap.add_argument("--keys", type=int, default=60000)
        ap.add_argument("--batch-procs", type=int, default=2 * os.cpu_count())
        ap.add_argument("--dir", default="/dev/shm/gthulhu-bench-kv")

    @staticmethod
    def prepare(a, bin_dir):
        """Every run starts from a copy of the same filled database."""
        seed, db = f"{a.dir}/seed", f"{a.dir}/db"
        if not os.path.isdir(seed):
            os.makedirs(a.dir, exist_ok=True)
            subprocess.run([f"{bin_dir}/kvstore", "--prepare", "--db", seed + ".new", "--keys", str(a.keys)], check=True)
            os.rename(seed + ".new", seed)
        shutil.rmtree(db, ignore_errors=True)
        shutil.copytree(seed, db)

    @staticmethod
    def procs(a):
        return [
            {"name": "service", "group": "latency", "cmd": [
                "kvstore", "--db", f"{a.dir}/db", "--readers", a.readers, "--interval-us", a.interval_us, "--gets", a.gets,
                "--writes-per-s", a.writes_per_s, "--compactions", a.compactions, "--keys", a.keys]},
            {"name": "batch", "group": "batch", "cmd": ["batchburn", "--procs", a.batch_procs]},
        ]

    @staticmethod
    def check(w):
        return []

    @staticmethod
    def overload(w):
        s = w.get("service")
        if s and s["completed"] < s["expected"]:
            yield f"service overloaded: {s['completed']} of {s['expected']} requests ran"
        if s and s["writes_completed"] < s["writes_expected"]:
            yield f"writer overloaded: {s['writes_completed']} of {s['writes_expected']} write batches ran"


if __name__ == "__main__":
    bench.main(RocksDB)
