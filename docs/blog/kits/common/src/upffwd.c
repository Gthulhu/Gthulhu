// SPDX-License-Identifier: Apache-2.0
// Minimal interrupt-driven *userspace* UPF worker: receive GTP-U on UDP
// --in-port, look up the TEID, spend --pkt-us of CPU (PDR/FAR/QER work),
// strip the header, forward to --out-port. It is not free5GC and not DPDK.
#include "upf.h"

int main(int argc, char **argv)
{
	double ipu = opt(argc, argv, "--ipu", 0);
	int in = udp_bind(opt(argc, argv, "--in-port", 2152));
	int out = udp_connect(opt(argc, argv, "--out-port", 2153));
	uint64_t iters = opt(argc, argv, "--pkt-us", 10) * ipu, x = 1, rx = 0, bad = 0;
	uint64_t end = start_ns(argc, argv) + (opt(argc, argv, "--warmup", 10) + opt(argc, argv, "--duration", 60) + 2) * 1e9;
	struct timeval tv = { .tv_usec = 200000 };
	uint32_t *pdr = xcalloc(SESSIONS, 4);
	uint8_t buf[2048];

	if (ipu <= 0) {
		fprintf(stderr, "usage: upffwd --ipu N [--pkt-us --in-port --out-port --warmup --duration]\n");
		return 2;
	}
	for (uint32_t i = 0; i < SESSIONS; i++)
		pdr[i] = i + 1;
	setsockopt(in, SOL_SOCKET, SO_RCVTIMEO, &tv, sizeof(tv));
	thread_setup("upf-worker");
	mlockall(MCL_CURRENT | MCL_FUTURE);
	while (mono_ns() < end) {
		ssize_t n = recv(in, buf, sizeof(buf), 0);
		struct gtpu *g = (void *)buf;
		uint32_t teid;

		if (n < 0)
			continue; // timeout: re-check the clock
		teid = n >= (ssize_t)sizeof(*g) ? ntohl(g->teid) : 0;
		if (!teid || g->type != 0xff || pdr[teid % SESSIONS] != teid % SESSIONS + 1) {
			bad++;
			continue;
		}
		x = work(iters, x);
		if (send(out, buf + sizeof(*g), n - sizeof(*g), 0) < 0)
			bad++;
		rx++;
	}
	printf("{\"forwarded\":%llu,\"bad\":%llu}\n", (unsigned long long)rx, (unsigned long long)bad);
	return x == 0;
}
