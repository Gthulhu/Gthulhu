// SPDX-License-Identifier: Apache-2.0
// Dedicated game server stand-in: --matches threads each simulate one match at
// a fixed tick rate, next to helper threads of the same process (bg.h).
//
// Tick k is due at start + k * interval. Its cost varies: --tick-us on average,
// from half to one and a half times that, and twice as much on every 64th tick
// (a burst of events). The sequence is the same in every run. A tick that ends
// after the next one is due is an overrun; the next one then starts late, as in
// a real single-threaded game loop.
//   start: due time -> tick begins     tick: due time -> tick done
#include "bg.h"

static double ipu, cost;
static uint64_t start, stop, interval, nwarm, nmeas;

struct match { pthread_t t; int id; uint64_t *start_l, *tick_l, n, over; };

static void *run(void *arg)
{
	struct match *m = arg;
	uint64_t x = 1, r = 88172645463325252ULL + 7919 * m->id, phase = interval * m->id / 7;

	thread_setup("game-tick");
	for (uint64_t k = 0; k < nwarm + nmeas; k++) {
		uint64_t due = start + phase + k * interval, w, e;
		double c;

		r ^= r << 13, r ^= r >> 7, r ^= r << 17;
		c = cost * (k % 64 == 63 ? 2 : 0.5 + (r % 1001) / 1000.0);
		if (mono_ns() < due)
			sleep_until(due);
		w = mono_ns();
		if (w > stop + 5 * NSEC)
			break; // hopelessly behind; "completed" exposes it
		x = work(c * ipu, x);
		e = mono_ns();
		if (k >= nwarm) {
			m->start_l[m->n] = w - due;
			m->tick_l[m->n++] = e - due;
			m->over += e - due > interval;
		}
	}
	return (void *)(uintptr_t)(x & 1);
}

int main(int argc, char **argv)
{
	double warm = opt(argc, argv, "--warmup", 10), dur = opt(argc, argv, "--duration", 60);
	int nm = opt(argc, argv, "--matches", 2), nbg;
	uint64_t *s, *t, n = 0, over = 0, want;
	struct match *m = xcalloc(nm, sizeof(*m));
	struct bg *b;

	ipu = opt(argc, argv, "--ipu", 0);
	cost = opt(argc, argv, "--tick-us", 4000);
	interval = 1e9 / opt(argc, argv, "--hz", 64);
	if (ipu <= 0 || nm < 1) {
		fprintf(stderr, "usage: gameserver --ipu N [--matches --hz --tick-us --bg-threads --bg-burst-us --bg-pause-us]\n");
		return 2;
	}
	nwarm = warm * 1e9 / interval;
	nmeas = dur * 1e9 / interval;
	want = nmeas * nm;
	s = xcalloc(want, 8);
	t = xcalloc(want, 8);
	for (int i = 0; i < nm; i++) {
		m[i].id = i;
		m[i].start_l = xcalloc(nmeas, 8);
		m[i].tick_l = xcalloc(nmeas, 8);
	}
	mlockall(MCL_CURRENT | MCL_FUTURE);
	start = start_ns(argc, argv);
	stop = start + (warm + dur) * 1e9;
	b = bg_start(argc, argv, ipu, start + warm * 1e9, stop, &nbg);
	for (int i = 0; i < nm; i++)
		if (pthread_create(&m[i].t, NULL, run, &m[i]))
			die("pthread_create");
	for (int i = 0; i < nm; i++) {
		pthread_join(m[i].t, NULL);
		memcpy(s + n, m[i].start_l, m[i].n * 8);
		memcpy(t + n, m[i].tick_l, m[i].n * 8);
		n += m[i].n;
		over += m[i].over;
	}
	printf("{\"expected\":%llu,\"completed\":%llu,\"overrun_pct\":%.3f,", (unsigned long long)want,
	       (unsigned long long)n, 100.0 * (over + want - n) / want);
	json_dist("start", s, n);
	printf(",");
	json_dist("tick", t, n);
	printf(",\"helper_units_per_s\":%.3f}\n", bg_join(b, nbg) / dur);
	return 0;
}
