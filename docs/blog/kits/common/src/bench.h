/* SPDX-License-Identifier: Apache-2.0
 * Helpers shared by the experiment-kit workloads. */
#ifndef BENCH_H
#define BENCH_H
#ifndef _GNU_SOURCE
#define _GNU_SOURCE
#endif
#include <errno.h>
#include <pthread.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/mman.h>
#include <sys/prctl.h>
#include <time.h>
#include <unistd.h>

#define NSEC 1000000000ULL

static inline uint64_t clock_ns(clockid_t c)
{
	struct timespec ts;
	clock_gettime(c, &ts);
	return (uint64_t)ts.tv_sec * NSEC + ts.tv_nsec;
}
static inline uint64_t mono_ns(void) { return clock_ns(CLOCK_MONOTONIC); }

static inline void sleep_until(uint64_t t)
{
	struct timespec ts = { .tv_sec = t / NSEC, .tv_nsec = t % NSEC };
	while (clock_nanosleep(CLOCK_MONOTONIC, TIMER_ABSTIME, &ts, NULL) == EINTR)
		;
}

/* A fixed amount of CPU work. The amount is an iteration count, never a time,
 * so every run and every scheduler executes the same instructions. */
static inline uint64_t work(uint64_t iters, uint64_t x)
{
	for (uint64_t i = 0; i < iters; i++) {
		x = x * 6364136223846793005ULL + 1442695040888963407ULL;
		__asm__ volatile("" : "+r"(x));
	}
	return x;
}

static inline void die(const char *what)
{
	perror(what);
	exit(1);
}

static inline void *xcalloc(size_t n, size_t sz)
{
	void *p = calloc(n ? n : 1, sz);
	if (!p)
		die("calloc");
	memset(p, 0, (n ? n : 1) * sz); /* fault the pages in before measuring */
	return p;
}

/* Default timer slack is 50us, which would hide in every wakeup sample. */
static inline void thread_setup(const char *comm)
{
	prctl(PR_SET_NAME, comm, 0, 0, 0);
	prctl(PR_SET_TIMERSLACK, 1UL, 0, 0, 0);
}

static int cmp_u64(const void *a, const void *b)
{
	uint64_t x = *(const uint64_t *)a, y = *(const uint64_t *)b;
	return (x > y) - (x < y);
}

/* Exact nearest-rank percentiles, in microseconds, from raw samples. */
static inline void json_dist(const char *name, uint64_t *v, size_t n)
{
	static const struct { const char *k; double q; } qs[] = {
		{ "p50", .5 }, { "p90", .9 }, { "p99", .99 }, { "p999", .999 } };
	double sum = 0;

	printf("\"%s\":{\"count\":%zu", name, n);
	if (n) {
		qsort(v, n, sizeof(*v), cmp_u64);
		for (size_t i = 0; i < n; i++)
			sum += v[i];
		for (size_t i = 0; i < sizeof(qs) / sizeof(qs[0]); i++) {
			size_t r = (size_t)(qs[i].q * n + 0.999999);
			if (r < 1)
				r = 1;
			if (r > n)
				r = n;
			printf(",\"%s_us\":%.3f", qs[i].k, v[r - 1] / 1e3);
		}
		printf(",\"max_us\":%.3f,\"mean_us\":%.3f", v[n - 1] / 1e3, sum / n / 1e3);
	}
	printf("}");
}

/* --name value parsing, with a default. */
static inline double opt(int argc, char **argv, const char *name, double def)
{
	for (int i = 1; i + 1 < argc; i++)
		if (!strcmp(argv[i], name))
			return atof(argv[i + 1]);
	return def;
}

/* When the warmup starts, on CLOCK_MONOTONIC. The harness gives every process
 * the same value: otherwise a process starved during its own startup would
 * measure a later window than its neighbours. */
static inline uint64_t start_ns(int argc, char **argv)
{
	uint64_t t = opt(argc, argv, "--start-ns", 0);
	return t ? t : mono_ns() + 100000000;
}
#endif
