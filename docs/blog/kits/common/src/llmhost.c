// SPDX-License-Identifier: Apache-2.0
// Host-side (CPU) skeleton of an LLM serving process. There is NO GPU and NO
// model: the GPU forward pass is a timer of --gpu-us. What is real is the CPU
// scheduling problem around it.
//
//   EngineCore thread: [prep CPU] -> launch -> (GPU timer) -> wake -> [post CPU]
//   Tokenizer threads: open-loop request arrivals, --tok-us of CPU each
//
//   step:     one engine iteration; a proxy for inter-token latency
//   gpu_idle: GPU finished -> next launch; the accelerator waits on the CPU
//   ttft:     request due -> end of the first engine step that includes it
#include "bench.h"
#include <stdatomic.h>

#define RING 65536
struct lane {
	pthread_t t;
	int id;
	uint64_t q[RING]; // due times of tokenized requests (single producer/consumer)
	_Atomic uint64_t head, tail;
	uint64_t dropped;
};

static uint64_t start, mbegin, mend, req_iv, tok_iters;
static _Atomic int stop;

static void *tokenizer(void *arg)
{
	struct lane *l = arg;
	uint64_t x = l->id + 1;

	thread_setup("Tokenizer");
	for (uint64_t k = 0; !stop; k++) {
		uint64_t due = start + req_iv * l->id / 3 + k * req_iv;

		if (mono_ns() < due)
			sleep_until(due);
		x = work(tok_iters, x);
		if (l->head - l->tail == RING) {
			l->dropped++;
			continue;
		}
		l->q[l->head % RING] = due;
		l->head++;
	}
	return (void *)(uintptr_t)(x & 1);
}

int main(int argc, char **argv)
{
	double ipu = opt(argc, argv, "--ipu", 0);
	int lanes = opt(argc, argv, "--tokenizers", 2);
	double warm = opt(argc, argv, "--warmup", 10), dur = opt(argc, argv, "--duration", 60);
	double gpu_us = opt(argc, argv, "--gpu-us", 8000), rps = opt(argc, argv, "--rps", 40);
	double prep_us = opt(argc, argv, "--prep-us", 400), post_us = opt(argc, argv, "--post-us", 300);
	uint64_t gpu = gpu_us * 1e3, prep, post, x = 1, done = 0, t0, busy = 0;
	size_t cap, nstep = 0, nidle = 0, nttft = 0, cap_ttft;
	uint64_t *step, *idle, *ttft, dropped = 0;
	struct lane *l;

	if (ipu <= 0 || lanes < 1 || rps <= 0 || gpu < 1000) {
		fprintf(stderr, "usage: llmhost --ipu N [--tokenizers --rps --tok-us --prep-us --post-us --gpu-us --warmup --duration]\n");
		return 2;
	}
	prep = prep_us * ipu;
	post = post_us * ipu;
	tok_iters = opt(argc, argv, "--tok-us", 5000) * ipu;
	req_iv = 1e9 * lanes / rps;
	cap = dur * 1e9 / gpu + 16;
	cap_ttft = dur * rps * 2 + 1024;
	step = xcalloc(cap, 8);
	idle = xcalloc(cap, 8);
	ttft = xcalloc(cap_ttft, 8);
	l = xcalloc(lanes, sizeof(*l));
	mlockall(MCL_CURRENT | MCL_FUTURE);
	start = start_ns(argc, argv);
	mbegin = start + (uint64_t)(warm * 1e9);
	mend = mbegin + (uint64_t)(dur * 1e9);
	for (int i = 0; i < lanes; i++) {
		l[i].id = i;
		if (pthread_create(&l[i].t, NULL, tokenizer, &l[i]))
			die("pthread_create");
	}
	thread_setup("EngineCore"); // the comm vLLM's engine process uses
	sleep_until(start);

	for (t0 = mono_ns(); t0 < mend; ) {
		uint64_t launch, now, taken[64];
		int in = t0 >= mbegin;

		for (int i = 0; i < lanes && i < 64; i++)
			taken[i] = l[i].head; // admit everything tokenized so far
		x = work(prep, x);
		launch = mono_ns();
		if (in && done && nidle < cap)
			idle[nidle++] = launch - done;
		done = launch + gpu;
		sleep_until(done);
		x = work(post, x);
		now = mono_ns();
		if (in && nstep < cap) {
			step[nstep++] = now - t0;
			busy += gpu;
		}
		for (int i = 0; i < lanes && i < 64; i++)
			while (l[i].tail < taken[i]) {
				uint64_t due = l[i].q[l[i].tail % RING];

				if (due >= mbegin && nttft < cap_ttft)
					ttft[nttft++] = now - due;
				l[i].tail++;
			}
		t0 = now;
	}
	stop = 1;
	for (int i = 0; i < lanes; i++) {
		pthread_join(l[i].t, NULL);
		dropped += l[i].dropped;
	}
	printf("{\"ideal_step_us\":%.1f,\"steps\":%zu,\"steps_per_s\":%.3f,\"gpu_busy_pct\":%.3f,"
	       "\"requests_expected\":%.0f,\"requests_first_token\":%zu,\"dropped\":%llu,",
	       prep_us + gpu_us + post_us, nstep, nstep / dur, 100.0 * busy / (dur * 1e9),
	       dur * rps, nttft, (unsigned long long)dropped);
	json_dist("step", step, nstep);
	printf(",");
	json_dist("gpu_idle", idle, nidle);
	printf(",");
	json_dist("ttft", ttft, nttft);
	printf("}\n");
	return x == 0;
}
