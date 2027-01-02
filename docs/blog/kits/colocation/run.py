#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""Co-location: a latency-sensitive service next to CPU-saturating batch jobs."""
import os
import sys

DIR = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, os.path.join(DIR, "..", "common"))
import bench  # noqa: E402


class Colocation:
    __doc__ = __doc__
    name, dir, boost_comm = "coloc", DIR, r"^latprobe$"
    arms = [x for x in bench.ARMS if x not in ("eevdf-nice", "eevdf-fifo")]

    @staticmethod
    def args(ap):
        ap.add_argument("--threads", type=int, default=2, help="service threads")
        ap.add_argument("--interval-us", type=float, default=1000, help="time between requests, per thread")
        ap.add_argument("--service-us", type=float, default=200, help="CPU cost of a request")
        ap.add_argument("--batch-procs", type=int, default=2 * os.cpu_count())
        ap.add_argument("--batch-ws-kb", type=int, default=0, help="per-process memory walk, to add cache pressure")

    @staticmethod
    def procs(a):
        return [
            {"name": "service", "group": "latency", "cmd": [
                "latprobe", "--threads", a.threads, "--interval-us", a.interval_us, "--service-us", a.service_us]},
            {"name": "batch", "group": "batch", "cmd": [
                "batchburn", "--procs", a.batch_procs, "--ws-kb", a.batch_ws_kb]},
        ]

    @staticmethod
    def check(w):
        return []

    @staticmethod
    def overload(w):
        s = w.get("service")
        if s and s["completed"] < s["expected"]:
            yield f"service overloaded: {s['completed']} of {s['expected']} requests ran"


if __name__ == "__main__":
    bench.main(Colocation)
