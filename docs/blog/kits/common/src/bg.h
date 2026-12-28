/* SPDX-License-Identifier: Apache-2.0
 * Helper threads inside the measured process: CPU work that nobody waits for,
 * such as saves, compression, scans or shader builds. They share the process,
 * and so the Pod and its cgroup, with the threads that have a deadline.
 *   --bg-threads N  --bg-burst-us B  --bg-pause-us P   (P = 0: never sleep) */
#ifndef BG_H
#define BG_H
#include "bench.h"

struct bg { pthread_t t; uint64_t iters, pause, begin, end, units, burst_units; };

static void *bg_run(void *arg)
{
	struct bg *b = arg;
	uint64_t x = 1, now = 0;

	thread_setup("helper");
	while (now < b->end) {
		for (uint64_t i = 0; i < b->burst_units && now < b->end; i++) {
			x = work(b->iters, x);
			now = mono_ns();
			if (now >= b->begin && now < b->end)
				b->units++;
		}
		if (b->pause)
			sleep_until(now + b->pause);
	}
	return (void *)(uintptr_t)(x & 1);
}

static struct bg *bg_start(int argc, char **argv, double ipu, uint64_t begin, uint64_t end, int *n)
{
	struct bg *b;

	*n = opt(argc, argv, "--bg-threads", 0);
	b = xcalloc(*n, sizeof(*b));
	for (int i = 0; i < *n; i++) {
		b[i].iters = 1000 * ipu; /* one unit is 1 ms of work */
		b[i].burst_units = opt(argc, argv, "--bg-burst-us", 20000) / 1000;
		if (!b[i].burst_units)
			b[i].burst_units = 1;
		b[i].pause = opt(argc, argv, "--bg-pause-us", 20000) * 1e3;
		b[i].begin = begin;
		b[i].end = end;
		if (pthread_create(&b[i].t, NULL, bg_run, &b[i]))
			die("pthread_create");
	}
	return b;
}

static uint64_t bg_join(struct bg *b, int n)
{
	uint64_t units = 0;

	for (int i = 0; i < n; i++) {
		pthread_join(b[i].t, NULL);
		units += b[i].units;
	}
	return units;
}
#endif
