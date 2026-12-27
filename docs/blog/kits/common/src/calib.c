// SPDX-License-Identifier: Apache-2.0
// Prints how many work() iterations take one microsecond on an idle CPU. Run
// it once per session and pass the same value to every workload.
// "calib now" prints CLOCK_MONOTONIC instead, to choose a --start-ns.
#include "bench.h"

int main(int argc, char **argv)
{
	const uint64_t n = 20000000;
	uint64_t best = UINT64_MAX, x = 1;

	if (argc > 1 && !strcmp(argv[1], "now")) {
		printf("%llu\n", (unsigned long long)mono_ns());
		return 0;
	}
	for (int i = 0; i < 15; i++) {
		uint64_t t = mono_ns();
		x = work(n, x);
		t = mono_ns() - t;
		if (t < best)
			best = t;
	}
	printf("%.3f\n", n * 1e3 / best);
	return x == 0; // keeps x live; never 0 in practice
}
