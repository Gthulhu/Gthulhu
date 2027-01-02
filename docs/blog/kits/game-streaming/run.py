#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""Game streaming: software encoding (x264) with a frame deadline, next to helper threads of the same process and batch jobs.

Needs libx264-dev.
"""
import os
import sys

DIR = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, os.path.join(DIR, "..", "common"))
import bench  # noqa: E402


class Streaming:
    __doc__ = __doc__
    name, dir, boost_comm, helper_comm = "stream", DIR, r"^frame-enc$", r"^helper$"
    programs = ["frameenc"]
    arms = ["eevdf-solo", "eevdf-weighted", "eevdf-nice", "eevdf-fifo", "gthulhu-kernel", "gthulhu-kernel-boost"]

    @staticmethod
    def args(ap):
        ap.add_argument("--fps", type=float, default=60)
        ap.add_argument("--width", type=int, default=1920)
        ap.add_argument("--height", type=int, default=1080)
        ap.add_argument("--enc-threads", type=int, default=2, help="x264 slice threads")
        ap.add_argument("--bg-threads", type=int, default=os.cpu_count(), help="helper threads in the same process")
        ap.add_argument("--bg-burst-us", type=float, default=20000, help="work of a helper before it pauses")
        ap.add_argument("--bg-pause-us", type=float, default=20000, help="pause of a helper; 0 for none")
        ap.add_argument("--batch-procs", type=int, default=2 * os.cpu_count())

    @staticmethod
    def procs(a):
        return [
            {"name": "service", "group": "latency", "cmd": [
                "frameenc", "--fps", a.fps, "--width", a.width, "--height", a.height, "--enc-threads", a.enc_threads,
                "--bg-threads", a.bg_threads, "--bg-burst-us", a.bg_burst_us, "--bg-pause-us", a.bg_pause_us]},
            {"name": "batch", "group": "batch", "cmd": ["batchburn", "--procs", a.batch_procs]},
        ]

    @staticmethod
    def check(w):
        return []

    @staticmethod
    def overload(w):
        s = w.get("service")
        if s and s["completed"] < s["expected"]:
            yield f"encoder overloaded: {s['completed']} of {s['expected']} frames done"


if __name__ == "__main__":
    bench.main(Streaming)
