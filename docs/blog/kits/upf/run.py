#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""Telecom: an interrupt-driven userspace GTP-U forwarder sharing cores with batch jobs.

The load generator owns CPU 0; the forwarder and the batch jobs share the rest.
"""
import os
import sys

DIR = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, os.path.join(DIR, "..", "common"))
import bench  # noqa: E402


class UPF:
    __doc__ = __doc__
    name, dir, boost_comm = "upf", DIR, r"^upf-worker$"
    arms = ["eevdf-solo", "eevdf-equal", "eevdf-weighted", "eevdf-idle",
            "gthulhu-solo", "gthulhu-kernel", "gthulhu-kernel-boost"]

    @staticmethod
    def args(ap):
        ap.add_argument("--pps", type=float, default=5000)
        ap.add_argument("--pkt-us", type=float, default=10, help="CPU cost of a packet")
        ap.add_argument("--batch-procs", type=int, default=2 * max(1, os.cpu_count() - 1))

    @staticmethod
    def procs(a):
        cpus = sorted(os.sched_getaffinity(0))
        if len(cpus) < 2:
            sys.exit("this case needs at least 2 CPUs")
        gen, sut = {cpus[0]}, set(cpus[1:])
        return [
            {"name": "upf", "group": "latency", "cpus": sut, "cmd": ["upffwd", "--pkt-us", a.pkt_us]},
            {"name": "load", "group": "loadgen", "cpus": gen, "cmd": ["upfload", "--pps", a.pps]},
            {"name": "batch", "group": "batch", "cpus": sut, "cmd": ["batchburn", "--procs", a.batch_procs]},
        ]

    @staticmethod
    def check(w):
        s = w.get("load")
        if s and not s["fwd"]["count"]:
            yield "no packet came back"
        if s and s["gen_late"].get("p99_us", 0) > 1000:
            yield f"load generator was late (p99 {s['gen_late']['p99_us']} us): offered load is distorted"

    @staticmethod
    def overload(w):
        s = w.get("load")
        if s and s["loss_pct"] > 0:
            yield f"packet loss {s['loss_pct']}%; lost packets have no latency sample"


if __name__ == "__main__":
    bench.main(UPF)
