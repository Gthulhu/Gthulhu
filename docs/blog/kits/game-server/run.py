#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""Game server: fixed-rate tick loops next to helper threads of the same process and batch jobs."""
import os
import sys

DIR = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, os.path.join(DIR, "..", "common"))
import bench  # noqa: E402


class GameServer:
    __doc__ = __doc__
    name, dir, boost_comm, helper_comm = "game", DIR, r"^game-tick$", r"^helper$"
    arms = ["eevdf-solo", "eevdf-weighted", "eevdf-nice", "eevdf-fifo", "gthulhu-kernel", "gthulhu-kernel-boost"]

    @staticmethod
    def args(ap):
        ap.add_argument("--matches", type=int, default=2, help="matches, one tick thread each")
        ap.add_argument("--hz", type=float, default=64, help="tick rate")
        ap.add_argument("--tick-us", type=float, default=4000, help="mean CPU cost of a tick")
        ap.add_argument("--bg-threads", type=int, default=os.cpu_count(), help="helper threads in the server process")
        ap.add_argument("--bg-burst-us", type=float, default=20000, help="work of a helper before it pauses")
        ap.add_argument("--bg-pause-us", type=float, default=20000, help="pause of a helper; 0 for none")
        ap.add_argument("--batch-procs", type=int, default=2 * os.cpu_count())

    @staticmethod
    def procs(a):
        return [
            {"name": "service", "group": "latency", "cmd": [
                "gameserver", "--matches", a.matches, "--hz", a.hz, "--tick-us", a.tick_us, "--bg-threads", a.bg_threads,
                "--bg-burst-us", a.bg_burst_us, "--bg-pause-us", a.bg_pause_us]},
            {"name": "batch", "group": "batch", "cmd": ["batchburn", "--procs", a.batch_procs]},
        ]

    @staticmethod
    def check(w):
        return []

    @staticmethod
    def overload(w):
        s = w.get("service")
        if s and s["completed"] < s["expected"]:
            yield f"server overloaded: {s['completed']} of {s['expected']} ticks ran"


if __name__ == "__main__":
    bench.main(GameServer)
