#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""LLM serving, host side: an engine loop feeding an emulated GPU, plus tokenizers, next to batch jobs."""
import os
import sys

DIR = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, os.path.join(DIR, "..", "common"))
import bench  # noqa: E402


class LLM:
    __doc__ = __doc__
    name, dir, boost_comm = "llm", DIR, r"^EngineCore$"
    arms = ["eevdf-solo", "eevdf-equal", "eevdf-weighted", "eevdf-idle",
            "gthulhu-solo", "gthulhu-kernel", "gthulhu-kernel-boost"]

    @staticmethod
    def args(ap):
        ap.add_argument("--gpu-us", type=float, default=8000, help="emulated GPU time per step")
        ap.add_argument("--prep-us", type=float, default=400, help="engine CPU before each launch")
        ap.add_argument("--post-us", type=float, default=300, help="engine CPU after each step")
        ap.add_argument("--tokenizers", type=int, default=2)
        ap.add_argument("--rps", type=float, default=40)
        ap.add_argument("--tok-us", type=float, default=5000, help="CPU cost of tokenizing a request")
        ap.add_argument("--batch-procs", type=int, default=2 * os.cpu_count())
        ap.add_argument("--boost-tokenizers", action="store_true", help="boost the tokenizer threads too")

    @staticmethod
    def procs(a):
        if a.boost_tokenizers:
            LLM.boost_comm = r"^(EngineCore|Tokenizer)$"
        return [
            {"name": "engine", "group": "latency", "cmd": [
                "llmhost", "--gpu-us", a.gpu_us, "--prep-us", a.prep_us, "--post-us", a.post_us,
                "--tokenizers", a.tokenizers, "--rps", a.rps, "--tok-us", a.tok_us]},
            {"name": "batch", "group": "batch", "cmd": ["batchburn", "--procs", a.batch_procs]},
        ]

    @staticmethod
    def check(w):
        return []

    @staticmethod
    def overload(w):
        s = w.get("engine")
        if s and (s["dropped"] or s["requests_first_token"] < 0.95 * s["requests_expected"]):
            yield (f"tokenizers overloaded: {s['requests_first_token']} of {s['requests_expected']} "
                   "requests got a first token")


if __name__ == "__main__":
    bench.main(LLM)
