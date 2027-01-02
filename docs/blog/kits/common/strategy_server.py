#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""Stand-in for the per-node Decision Maker, for machines without Kubernetes.

Gthulhu fetches its strategies with GET /api/v1/scheduling/strategies. In a
cluster the Decision Maker answers; here this server does, listing every
thread that belongs to the given PIDs and whose name matches a regex.

Every TID is listed, not just the process: Gthulhu's kernel mode looks
priorities up by TID and has no fallback to the thread group.

    ./strategy_server.py --comm '^latprobe$' --priority 1 --slice-us 5000
"""
import argparse
import json
import os
import re
import threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer


def threads(pids=None, comm=".*"):
    """[(tid, start_time, comm)] of matching live threads; all PIDs if None."""
    out, rx = [], re.compile(comm)
    for pid in pids if pids is not None else [p for p in os.listdir("/proc") if p.isdigit()]:
        try:
            tids = os.listdir(f"/proc/{pid}/task")
        except OSError:
            continue
        for tid in tids:
            try:
                with open(f"/proc/{pid}/task/{tid}/stat") as f:
                    head, tail = f.read().rsplit(")", 1)
            except OSError:
                continue
            name = head.split("(", 1)[1]
            if rx.search(name):
                out.append((int(tid), int(tail.split()[19]), name))  # field 22
    return sorted(out)


class StrategyServer:
    def __init__(self, port, comm, priority, slice_us, pids=None):
        self.comm, self.priority, self.slice_ns = comm, priority, int(slice_us * 1000)
        self.pids = pids
        self.served = {}  # tid -> comm, everything ever handed to Gthulhu
        self.requests = 0
        outer = self

        class Handler(BaseHTTPRequestHandler):
            def reply(self, body):
                data = json.dumps(body).encode()
                self.send_response(200)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(data)))
                self.end_headers()
                self.wfile.write(data)

            def do_GET(self):
                if self.path != "/api/v1/scheduling/strategies":
                    return self.send_error(404)
                self.reply(outer.snapshot())

            def do_POST(self):  # Gthulhu posts metrics; accept and ignore
                self.rfile.read(int(self.headers.get("Content-Length") or 0))
                self.reply({"success": True})

            def log_message(self, *_):
                pass

        self.httpd = ThreadingHTTPServer(("127.0.0.1", port), Handler)
        self.port = self.httpd.server_address[1]
        threading.Thread(target=self.httpd.serve_forever, daemon=True).start()

    def snapshot(self):
        found = threads(self.pids, self.comm)
        self.requests += 1
        self.served.update({tid: name for tid, _, name in found})
        return {"success": True, "message": "", "scheduling": [
            {"pid": tid, "priority": self.priority, "execution_time": self.slice_ns, "startTime": start}
            for tid, start, _ in found]}

    def close(self):
        self.httpd.shutdown()
        self.httpd.server_close()


if __name__ == "__main__":
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--port", type=int, default=18099)
    ap.add_argument("--comm", required=True, help="regex on the thread name (/proc/<pid>/task/<tid>/comm)")
    ap.add_argument("--pid", action="append", help="limit to this PID (repeatable; default: every process)")
    ap.add_argument("--priority", type=int, default=1, help="kernel mode: 1-9 preempt, 10-20 vruntime credit")
    ap.add_argument("--slice-us", type=float, default=5000)
    a = ap.parse_args()
    s = StrategyServer(a.port, a.comm, a.priority, a.slice_us, a.pid)
    print(f"serving on 127.0.0.1:{s.port}; now matching:", threads(a.pid, a.comm))
    try:
        threading.Event().wait()
    except KeyboardInterrupt:
        s.close()
