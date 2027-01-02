// SPDX-License-Identifier: Apache-2.0
// Batch job stand-in: --procs processes that never sleep. Throughput is the
// number of fixed-size work units finished inside the measured window.
// --ws-kb adds a memory walk per unit, to contend for cache as well as CPU.
#include "bench.h"
#include <sys/wait.h>

int main(int argc, char **argv)
{
	int procs = opt(argc, argv, "--procs", 8);
	double ipu = opt(argc, argv, "--ipu", 0);
	double warm = opt(argc, argv, "--warmup", 10), dur = opt(argc, argv, "--duration", 60);
	size_t ws = opt(argc, argv, "--ws-kb", 0) * 1024;
	uint64_t iters = opt(argc, argv, "--unit-us", 1000) * ipu, total = 0, lo = UINT64_MAX, hi = 0;
	uint64_t begin = start_ns(argc, argv) + (uint64_t)(warm * 1e9), end = begin + (uint64_t)(dur * 1e9);
	uint64_t *cnt;

	if (ipu <= 0 || procs < 1) {
		fprintf(stderr, "usage: batchburn --ipu N [--procs --unit-us --ws-kb --warmup --duration]\n");
		return 2;
	}
	cnt = mmap(NULL, procs * 64, PROT_READ | PROT_WRITE, MAP_SHARED | MAP_ANONYMOUS, -1, 0);
	if (cnt == MAP_FAILED)
		die("mmap");
	thread_setup("batchburn");
	for (int i = 0; i < procs; i++) {
		pid_t pid = fork();

		if (pid < 0)
			die("fork");
		if (!pid) {
			volatile char *mem = ws ? xcalloc(ws, 1) : NULL;
			uint64_t x = i + 1, now;

			do {
				x = work(iters, x);
				for (size_t o = 0; o < ws; o += 64)
					mem[o]++;
				now = mono_ns();
				if (now >= begin && now < end)
					cnt[i * 8]++; // one cache line per process
			} while (now < end);
			_exit(0);
		}
	}
	while (wait(NULL) > 0 || errno == EINTR)
		;
	for (int i = 0; i < procs; i++) {
		uint64_t c = cnt[i * 8];
		total += c;
		lo = c < lo ? c : lo;
		hi = c > hi ? c : hi;
	}
	printf("{\"procs\":%d,\"units\":%llu,\"units_per_s\":%.3f,\"proc_min_units\":%llu,\"proc_max_units\":%llu}\n",
	       procs, (unsigned long long)total, total / dur,
	       (unsigned long long)lo, (unsigned long long)hi);
	return 0;
}
