// SPDX-License-Identifier: Apache-2.0
// Latency-sensitive service stand-in: each thread handles one "request" every
// --interval-us, costing --service-us of CPU.
//
// The schedule is open loop. Request k is due at start + k * interval whether
// or not request k-1 has finished, and latency counts from the due time, so a
// stall is charged to every request it delays (no coordinated omission).
//   wake: due time -> thread running   (scheduling delay plus queueing)
//   resp: due time -> request finished (what a client would see)
#include "bench.h"

static double ipu;
static uint64_t start, interval, iters, nwarm, nmeas, hard_stop;

struct thr { pthread_t t; int id; uint64_t *wake, *resp; size_t n; };

static void *run(void *arg)
{
	struct thr *s = arg;
	uint64_t x = s->id + 1, phase = interval * s->id / 7;

	thread_setup("latprobe");
	for (uint64_t k = 0; k < nwarm + nmeas; k++) {
		uint64_t due = start + phase + k * interval, w, e;

		if (mono_ns() < due)
			sleep_until(due);
		w = mono_ns();
		if (w > hard_stop)
			break; // hopelessly behind; "completed" exposes it
		x = work(iters, x);
		e = mono_ns();
		if (k >= nwarm) {
			s->wake[s->n] = w - due;
			s->resp[s->n++] = e - due;
		}
	}
	return (void *)(uintptr_t)(x & 1);
}

int main(int argc, char **argv)
{
	int nthr = opt(argc, argv, "--threads", 2);
	double svc = opt(argc, argv, "--service-us", 200);
	double warm = opt(argc, argv, "--warmup", 10), dur = opt(argc, argv, "--duration", 60);
	struct thr *t = xcalloc(nthr, sizeof(*t));
	uint64_t *wake, *resp;
	size_t n = 0;

	ipu = opt(argc, argv, "--ipu", 0);
	interval = opt(argc, argv, "--interval-us", 1000) * 1e3;
	if (ipu <= 0 || !interval || nthr < 1) {
		fprintf(stderr, "usage: latprobe --ipu N [--threads --interval-us --service-us --warmup --duration]\n");
		return 2;
	}
	iters = svc * ipu;
	nwarm = warm * 1e9 / interval;
	nmeas = dur * 1e9 / interval;
	thread_setup("latprobe");
	for (int i = 0; i < nthr; i++) {
		t[i].id = i;
		t[i].wake = xcalloc(nmeas, 8);
		t[i].resp = xcalloc(nmeas, 8);
	}
	mlockall(MCL_CURRENT | MCL_FUTURE);
	start = start_ns(argc, argv);
	hard_stop = start + (warm + dur) * 1e9 + 5 * NSEC;
	for (int i = 0; i < nthr; i++)
		if (pthread_create(&t[i].t, NULL, run, &t[i]))
			die("pthread_create");
	for (int i = 0; i < nthr; i++) {
		pthread_join(t[i].t, NULL);
		n += t[i].n;
	}
	wake = xcalloc(n, 8);
	resp = xcalloc(n, 8);
	for (size_t i = 0, o = 0; i < (size_t)nthr; o += t[i++].n) {
		memcpy(wake + o, t[i].wake, t[i].n * 8);
		memcpy(resp + o, t[i].resp, t[i].n * 8);
	}
	printf("{\"expected\":%llu,\"completed\":%zu,", (unsigned long long)nmeas * nthr, n);
	json_dist("wake", wake, n);
	printf(",");
	json_dist("resp", resp, n);
	printf("}\n");
	return 0;
}
